package finish

import (
	"math"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var reviewDirective = jsre.MustCompile(`^[\t ]*\/\/[\t ]+loadwise-reviewed[\t ]+([a-z][a-z0-9-]*)[\t ]+--[\t ]+(\S(?:[^\r\n]*[^\t \r\n])?)[\t ]*$`, "")

var reviewProtectedRules = map[string]bool{
	"file-placement": true, "folder-boundary": true, "data-access-boundary": true, "query-mutates-state": true,
}

var reviewScriptKinds = map[string]core.ScriptKind{
	".ts": core.ScriptKindTS, ".mts": core.ScriptKindTS, ".cts": core.ScriptKindTS, ".tsx": core.ScriptKindTSX,
	".js": core.ScriptKindJS, ".cjs": core.ScriptKindJS, ".mjs": core.ScriptKindJS, ".jsx": core.ScriptKindJSX,
}

type reviewedSource struct {
	text       string
	lines      []string
	lineStarts []int
	kind       core.ScriptKind
	tree       *ast.SourceFile
}

func (e *Env) reviewScriptKind(file string) (core.ScriptKind, bool) {
	kind, ok := reviewScriptKinds[strings.ToLower(e.Path.Extname(file))]
	return kind, ok
}

// readReviewedSource reads a script file that may hold directives, or is nil for one that cannot; the lines of each
// file read go to sourceLines.
func (e *Env) readReviewedSource(root, file string, sourceLines map[string][]string) *reviewedSource {
	kind, ok := e.reviewScriptKind(file)
	if !ok {
		return nil
	}
	absolute := e.Resolve(root, file)
	text, readable := e.Sources.Read(absolute)
	if !readable {
		return nil
	}
	text = strings.TrimPrefix(text, "\uFEFF")
	lines := strings.Split(text, "\n")
	sourceLines[absolute] = lines
	if !strings.Contains(text, "-reviewed") {
		return nil
	}
	entry := &reviewedSource{text: text, lines: lines, kind: kind}
	offset := 0
	for _, line := range lines {
		entry.lineStarts = append(entry.lineStarts, offset)
		offset += len(line) + 1
	}
	return entry
}

// ApplyReviewDirectives is maintainability/cli/review-directive applyReviewDirectives: a `// loadwise-reviewed <rule>
// -- <reason>` line comment above a finding (or on line 1 for a whole-file finding) makes it contextual. It returns
// the lines it split, by absolute path, for AssignMaintIDs.
func (e *Env) ApplyReviewDirectives(findings []*jsv.Object, root string) map[string][]string {
	sourceLines := map[string][]string{}
	files := map[string]*reviewedSource{}
	load := func(file string) *reviewedSource {
		if entry, seen := files[file]; seen {
			return entry
		}
		entry := e.readReviewedSource(root, file, sourceLines)
		files[file] = entry
		return entry
	}
	for _, finding := range findings {
		ruleID := JSString(finding.Get("ruleId"))
		file, isString := finding.Get("file").(string)
		line, isNumber := finding.Get("line").(float64)
		if !isString || !isNumber || !(line >= 1) || reviewProtectedRules[ruleID] {
			continue
		}
		if _, ok := e.reviewScriptKind(file); !ok {
			continue
		}
		entry := load(file)
		directiveLine := max(line-2, 0)
		if entry == nil || directiveLine != math.Trunc(directiveLine) || directiveLine >= float64(len(entry.lines)) {
			continue
		}
		index := int(directiveLine)
		previous := strings.TrimSuffix(entry.lines[index], "\r")
		if previous == "" {
			continue
		}
		match := reviewDirective.Exec(previous)
		if match == nil {
			continue
		}
		if matched, _ := match.Group(1); matched != ruleID {
			continue
		}
		if entry.tree == nil {
			entry.tree = e.reviewTree(e.Resolve(root, file), entry.text, entry.kind)
		}
		if isLineComment(entry.tree, entry.lineStarts[index]+strings.Index(previous, "//")) {
			reason, _ := match.Group(2)
			finding.Set("contextualReason", "Reviewed in source: "+reason)
		}
	}
	return sourceLines
}

// ReviewDirective is one `loadwise-reviewed` comment. It dismisses a finding on the next line, or on line 1 when it is
// line 1.
type ReviewDirective struct {
	RuleID string
	Line   int
}

// ListReviewDirectives is listReviewDirectives: the comments ApplyReviewDirectives would honour in a file's text,
// whether or not a finding sits below them.
func (e *Env) ListReviewDirectives(file, contents string) []ReviewDirective {
	kind, ok := e.reviewScriptKind(file)
	contents = strings.TrimPrefix(contents, "\uFEFF")
	if !ok || !strings.Contains(contents, "-reviewed") {
		return nil
	}
	var tree *ast.SourceFile
	var directives []ReviewDirective
	offset := 0
	for index, rawLine := range strings.Split(contents, "\n") {
		line := strings.TrimSuffix(rawLine, "\r")
		if match := reviewDirective.Exec(line); match != nil {
			if tree == nil {
				tree = e.reviewTree(file, contents, kind)
			}
			if isLineComment(tree, offset+strings.Index(line, "//")) {
				ruleID, _ := match.Group(1)
				directives = append(directives, ReviewDirective{RuleID: ruleID, Line: index + 1})
			}
		}
		offset += len(rawLine) + 1
	}
	return directives
}

func (e *Env) reviewTree(file, text string, kind core.ScriptKind) *ast.SourceFile {
	// Standalone directive checks can supply a relative file and no working
	// directory. The compiler requires an absolute name even for in-memory text.
	if !tspath.PathIsAbsolute(file) {
		file = tspath.GetNormalizedAbsolutePath(e.Resolve(file), "/")
	}
	if e.Sources != nil {
		if tree := e.Sources.Tree(file); tree != nil && tree.ScriptKind == kind && tree.Text() == text {
			return tree
		}
	}
	return parseWithKind(file, text, kind)
}

func parseWithKind(name, text string, kind core.ScriptKind) *ast.SourceFile {
	normalized := tspath.NormalizePath(name)
	options := ast.SourceFileParseOptions{FileName: normalized, Path: tspath.Path(normalized)}
	return parser.ParseSourceFile(options, text, kind)
}

// isLineComment: template text, JSX and block comments can look like a directive; only a line comment in a token's
// leading trivia counts.
func isLineComment(source *ast.SourceFile, offset int) bool {
	text := source.Text()
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if offset < node.Pos() || offset >= node.End() {
			return false
		}
		if offset < scanner.GetTokenPosOfNode(node, source, false) {
			for comment := range scanner.GetLeadingCommentRanges(nil, text, node.Pos()) {
				if comment.Pos() == offset && comment.Kind == ast.KindSingleLineCommentTrivia {
					return true
				}
			}
			return false
		}
		found := false
		node.ForEachChild(func(child *ast.Node) bool {
			if tsx.IsReparsed(child) || offset < child.Pos() || offset >= child.End() {
				return false
			}
			found = visit(child)
			return true
		})
		return found
	}
	return visit(source.AsNode())
}

// SortMaintFindings is the maintainability scan's order: file, line, column, then rule, comparing like localeCompare.
func SortMaintFindings(findings []*jsv.Object) {
	text := func(finding *jsv.Object, key string) string {
		if value, ok := finding.Get(key).(string); ok {
			return value
		}
		return ""
	}
	number := func(finding *jsv.Object, key string) float64 { return numberOr(finding.Get(key), 0) }
	jskit.SortStable(findings, func(left, right *jsv.Object) int {
		if order := jskit.LocaleCompare(text(left, "file"), text(right, "file")); order != 0 {
			return order
		}
		if order := number(left, "line") - number(right, "line"); order != 0 {
			return sign(order)
		}
		if order := number(left, "column") - number(right, "column"); order != 0 {
			return sign(order)
		}
		return jskit.LocaleCompare(text(left, "ruleId"), text(right, "ruleId"))
	})
}

func sign(value float64) int {
	if value < 0 {
		return -1
	}
	if value > 0 {
		return 1
	}
	return 0
}
