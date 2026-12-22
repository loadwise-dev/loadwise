package checkrun

// The anchors a saved decision is matched by, for Node callers: the declaration path of
// lib/shared/analysis/declaration-path.ts, the context fingerprint of context-fingerprint.ts and the normalized line of
// lib/shared/reporting/baseline-lines.ts. They are the readers a baseline uses, so both sides agree.

import (
	"slices"
	"sort"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// Location is a line of an absolute file, with the finding's one-based column when it has one.
type Location struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Column *int   `json:"column,omitempty"`
}

// Anchor is what a location is recognized by; a field is absent where the TypeScript readers return undefined.
type Anchor struct {
	DeclarationPath    []string `json:"declarationPath"`
	ContextFingerprint *string  `json:"contextFingerprint,omitempty"`
	StatementLine      *string  `json:"statementLine,omitempty"`
}

type fileAnchors struct {
	paths        map[float64][]string
	fingerprints map[int]func(column *int) string
	lines        map[int]string
}

// Anchors reads the anchors of the locations. texts replaces a file's contents on disk. Requested lines of one
// statement are told apart by their order among the lines requested here; independent gives each the order of a
// statement's only line, as a saved verdict has.
func Anchors(locations []Location, texts map[string]string, independent bool) []Anchor {
	requested := map[string]map[float64]bool{}
	for _, location := range locations {
		if requested[location.File] == nil {
			requested[location.File] = map[float64]bool{}
		}
		requested[location.File][float64(location.Line)] = true
	}
	files := map[string]fileAnchors{}
	for file, lines := range requested {
		files[file] = anchorsOfFile(file, lines, texts, independent)
	}
	anchors := make([]Anchor, len(locations))
	for index, location := range locations {
		found := files[location.File]
		anchor := Anchor{DeclarationPath: append([]string{}, found.paths[float64(location.Line)]...)}
		if fingerprint, ok := found.fingerprints[location.Line]; ok {
			value := fingerprint(location.Column)
			anchor.ContextFingerprint = &value
		}
		if line, ok := found.lines[location.Line]; ok {
			anchor.StatementLine = &line
		}
		anchors[index] = anchor
	}
	return anchors
}

func anchorsOfFile(file string, requested map[float64]bool, texts map[string]string, independent bool) fileAnchors {
	found := fileAnchors{fingerprints: map[int]func(*int) string{}, lines: map[int]string{}}
	isScript, isComponent := contextScriptFile.MatchString(file), sharedmisc.IsComponentFile(file)
	if !isScript && !isComponent {
		return found
	}
	text, ok := texts[file]
	if !ok {
		raw, err := observed.ReadFile(file)
		if err != nil {
			return found
		}
		text = system.DecodeUTF8(raw)
	}
	if isComponent {
		if script, err := sharedmisc.ExtractComponentScript(file, text); err == nil && script != nil {
			found.paths = finish.IndexDeclarationPaths(parseText(file+script.Extension, script.Text), requested)
		}
		return found
	}
	source := parseText(file, text)
	found.paths = finish.IndexDeclarationPaths(source, requested)
	if len(source.Diagnostics()) > 0 {
		return found
	}
	lines := make([]float64, 0, len(requested))
	for line := range requested {
		lines = append(lines, line)
	}
	slices.Sort(lines)
	starts, tokens := source.ECMALineMap(), sourceTokens(source)
	ordinals := map[*ast.Node]int{}
	for _, number := range lines {
		line := int(number)
		offset, ok := firstNonBlankOffset(source, line)
		if !ok {
			continue
		}
		from, to := int(starts[line-1]), len(text)
		if line < len(starts) {
			to = int(starts[line])
		}
		if from < to {
			first := sort.Search(len(tokens), func(index int) bool { return tokens[index].end > from })
			if normalized, ok := normalizedRow(text, from, to, tokens[first:]); ok {
				found.lines[line] = normalized
			}
		}
		statement := innermostStatement(source, offset)
		if statement == nil {
			continue
		}
		ordinal := ordinals[statement]
		if !independent {
			ordinals[statement]++
		}
		fingerprinted := fingerprintedStatement{statement: statement, ordinal: ordinal, names: found.paths[number]}
		found.fingerprints[line] = func(column *int) string {
			if column == nil {
				return contextFingerprint(source, fingerprinted, requestedPosition{line: line})
			}
			return contextFingerprint(source, fingerprinted, requestedPosition{line: line, column: *column, hasColumn: true})
		}
	}
	return found
}

// parseText is ts.createSourceFile(name, text, ScriptTarget.Latest): the kind comes from the name.
func parseText(name, text string) *ast.SourceFile {
	normalized := tspath.NormalizePath(name)
	kind := core.GetScriptKindFromFileName(strings.ToLower(normalized))
	if kind == core.ScriptKindUnknown {
		kind = core.ScriptKindTS
	}
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: normalized, Path: tspath.Path(normalized)}, text, kind)
}
