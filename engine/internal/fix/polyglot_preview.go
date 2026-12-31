package fix

// `--polyglot-preview`, a read-only preview of removing one Python debugger call. It never writes.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/polyglot"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

const (
	debuggerRule       = "python-interactive-debugger"
	previewSourceLimit = 16 * 1024
	breakpointCall     = "breakpoint()"
	breakpointFix      = "pass"
	previewRules       = `{"language":"Python","severity":"warning","message":"preview-error","id":"preview-error","rule":{"kind":"ERROR"}}
---
{"language":"Python","severity":"warning","message":"preview-function","id":"preview-function","rule":{"kind":"function_definition"}}
---
{"language":"Python","severity":"warning","message":"preview-call","id":"preview-call","rule":{"kind":"expression_statement","regex":"^breakpoint\\(\\)$"}}
---
{"language":"Python","severity":"warning","message":"preview-pass","id":"preview-pass","rule":{"kind":"pass_statement"}}`
)

// previewParserTimeout is a variable for its test.
var previewParserTimeout = 10 * time.Second

var (
	lineEnd        = regexp.MustCompile(`\r?\n`)
	ignoredRow     = regexp.MustCompile(`^[ \t]*(?:#[^\r\n]*)?$`)
	functionHeader = regexp.MustCompile(`^def ([A-Za-z_][A-Za-z_0-9]*)\(\):[ \t]*(?:#[^\r\n]*)?$`)
	debuggerRow    = regexp.MustCompile(`^ {4}breakpoint\(\)[ \t]*(?:#[^\r\n]*)?$`)
	codingCookie   = regexp.MustCompile(`^[ \t]*#.*coding[:=]`)
	unsafeNames    = strings.Fields("False None True __debug__ and as assert async await break breakpoint class continue def del elif else except finally " +
		"for from global if import in is lambda nonlocal not or pass raise return try while with yield")
)

func readPreviewSource(file string) ([]byte, error) {
	const linked = "Python preview needs a small regular file without links."
	real, err := fixwrite.RealTarget(file)
	if err != nil {
		return nil, err
	}
	source, ok, changed, err := fixwrite.ReadUnlinkedFile(file, previewSourceLimit)
	switch {
	case changed:
		return nil, errors.New("The Python preview file changed while opening it.")
	case err != nil:
		return nil, err
	case !ok || real != file:
		return nil, errors.New(linked)
	case !utf8.Valid(source) || bytes.IndexByte(source, 0) >= 0:
		return nil, errors.New("Python preview needs exact UTF-8 source bytes.")
	}
	return source, nil
}

// requireKnownModule recognizes the entire supported subset of Python. Tree-sitter can recover from a missing token
// without an ERROR node, so the absence of one does not mean the source is valid.
func requireKnownModule(source []byte) error {
	rows := lineEnd.Split(string(source), -1)
	executable := slices.DeleteFunc(slices.Clone(rows), ignoredRow.MatchString)
	known := !slices.ContainsFunc(rows[:min(2, len(rows))], codingCookie.MatchString) && len(executable) == 2
	if known {
		header := functionHeader.FindStringSubmatch(executable[0])
		known = header != nil && !slices.Contains(unsafeNames, header[1]) && debuggerRow.MatchString(executable[1])
	}
	if !known {
		return errors.New("Python preview requires one zero-argument function with just a standalone breakpoint() statement.")
	}
	return nil
}

func matchesOf(matches []*polyglot.Match, rule string) []*polyglot.Match {
	return slices.DeleteFunc(slices.Clone(matches), func(match *polyglot.Match) bool { return match.RuleID != rule })
}

func parsePreview(binary, config string, source []byte) ([]*polyglot.Match, error) {
	ctx, cancel := context.WithTimeout(context.Background(), previewParserTimeout)
	defer cancel()
	matches, err := polyglot.ScanStdin(ctx, binary, config, previewRules, source)
	switch {
	case ctx.Err() != nil || err == nil && matches == nil:
		return nil, errors.New("The Python parser did not validate the preview.")
	case err != nil:
		return nil, err
	case len(matchesOf(matches, "preview-error")) > 0 || len(matchesOf(matches, "preview-function")) != 1:
		return nil, errors.New("The Python parser rejected the preview shape.")
	}
	return matches, nil
}

func hashOf(source []byte) string {
	sum := sha256.Sum256(source)
	return hex.EncodeToString(sum[:])
}

func utf16Length(source []byte) float64 { return float64(len(utf16.Encode([]rune(string(source))))) }

// pythonPreview is a verified replacement of the debugger call at start.
type pythonPreview struct {
	relative   string
	source     []byte
	start, end int
}

func (session *Session) pythonPreview(finding *jsv.Object, c *command) error {
	name := finding.Str("file")
	line, hasLine := finding.Int("line")
	if finding.Str("ruleId") != debuggerRule || !strings.HasSuffix(strings.ToLower(name), ".py") || !hasLine {
		return errors.New("This finding is outside the Python debugger preview pilot.")
	}
	preview, err := session.verifiedPreview(finding, c, name, line)
	if err != nil {
		return err
	}
	if c.json {
		session.print(jsv.MustStringify(preview.report(finding, c.pythonPreviewHash), 0) + "\n")
		return nil
	}
	session.print(text.TerminalSafe("Review-only Python preview for "+preview.relative+":"+lineOf(finding)+"\n-"+breakpointCall+"\n+"+breakpointFix+
		"\nReview whether the debugger or a custom breakpoint hook is intentional.") + "\n")
	return nil
}

func (session *Session) verifiedPreview(finding *jsv.Object, c *command, name string, line int) (*pythonPreview, error) {
	root, err := fixwrite.RealTarget(c.scope.Directory)
	if err != nil {
		return nil, err
	}
	access, err := fixwrite.NewProjectAccess([]string{root}, root)
	if err != nil {
		return nil, err
	}
	file := fixwrite.Resolve(root, name)
	if err := access.RequireFixable(file); err != nil {
		return nil, err
	}
	source, err := readPreviewSource(file)
	if err != nil {
		return nil, err
	}
	if hashOf(source) != c.pythonPreviewHash {
		return nil, errors.New("The saved source hash no longer matches the Python file.")
	}
	if err := requireKnownModule(source); err != nil {
		return nil, err
	}
	binary := polyglot.Binary(session.PackageRoot)
	if binary == "" {
		return nil, errors.New("Python preview requires the optional ast-grep scanner.")
	}
	config := filepath.Join(session.PackageRoot, "polyglot", "maintainability", "sgconfig.yml")
	matches, err := parsePreview(binary, config, source)
	if err != nil {
		return nil, err
	}
	calls := matchesOf(matches, "preview-call")
	column, hasColumn := finding.Int("column")
	if len(calls) != 1 || calls[0].Range.Start == nil || calls[0].Range.Start.Line+1 != line || !hasColumn ||
		calls[0].Range.Start.Column+1 != column || calls[0].Text != breakpointCall {
		return nil, errors.New("The saved finding no longer identifies one standalone Python debugger call.")
	}
	start, end := calls[0].Range.ByteOffset.Start, calls[0].Range.ByteOffset.End
	if start < 0 || end != start+len(breakpointCall) || end > len(source) || string(source[start:end]) != breakpointCall {
		return nil, errors.New("The parser byte range does not match the original Python source.")
	}
	preview := &pythonPreview{system.RelativePosix(root, file), source, start, end}
	guard, err := NewGuard(c.scope, session.warn)
	if err != nil {
		return nil, err
	}
	allowed, err := guard.allows([]edit.Change{{File: preview.relative, Line: line, Before: breakpointCall, After: breakpointFix}})
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, errors.New("The Python preview extends outside the verified changed lines or workspace.")
	}
	return preview, preview.confirm(file, binary, config, guard)
}

// confirm parses the edited source, and checks that the file is still the one the preview was made from.
func (preview *pythonPreview) confirm(file, binary, config string, guard *Guard) error {
	edited := slices.Concat(preview.source[:preview.start], []byte(breakpointFix), preview.source[preview.end:])
	matches, err := parsePreview(binary, config, edited)
	if err != nil {
		return err
	}
	pass := matchesOf(matches, "preview-pass")
	if len(pass) != 1 || pass[0].Range.ByteOffset.Start != preview.start || pass[0].Range.ByteOffset.End != preview.start+len(breakpointFix) ||
		len(matchesOf(matches, "preview-call")) > 0 {
		return errors.New("The same Python parser did not confirm the intended replacement.")
	}
	before, after := string(preview.source), string(edited)
	if err := guard.Validate([]fixwrite.Edit{{File: file, Before: &before, After: &after}}); err != nil {
		return err
	}
	current, err := readPreviewSource(file)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, preview.source) {
		return errors.New("The source changed while preparing the Python preview.")
	}
	return nil
}

func (preview *pythonPreview) report(finding *jsv.Object, hash string) *jsv.Object {
	change := jsv.NewObject(
		jsv.Member{Key: "startByte", Value: float64(preview.start)}, jsv.Member{Key: "endByte", Value: float64(preview.end)},
		jsv.Member{Key: "startUtf16", Value: utf16Length(preview.source[:preview.start])}, jsv.Member{Key: "endUtf16", Value: utf16Length(preview.source[:preview.end])},
		jsv.Member{Key: "before", Value: breakpointCall}, jsv.Member{Key: "after", Value: breakpointFix})
	return jsv.NewObject(
		jsv.Member{Key: "id", Value: finding.Get("id")}, jsv.Member{Key: "file", Value: preview.relative}, jsv.Member{Key: "line", Value: finding.Get("line")},
		jsv.Member{Key: "dryRun", Value: true}, jsv.Member{Key: "requiresReview", Value: true}, jsv.Member{Key: "sourceHash", Value: hash},
		jsv.Member{Key: "edit", Value: change})
}
