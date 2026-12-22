package checkrun

// normalizedBaselineLines of lib/shared/reporting/baseline-lines.ts and the context fingerprints a baseline records.

import (
	"slices"
	"sort"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const baselineTokensPrefix = "\x00baseline-tokens-v1\x00"

var statementTerminators = map[ast.Kind]bool{
	ast.KindExpressionStatement: true, ast.KindVariableStatement: true, ast.KindReturnStatement: true,
	ast.KindThrowStatement: true, ast.KindBreakStatement: true, ast.KindContinueStatement: true,
	ast.KindDebuggerStatement: true, ast.KindImportDeclaration: true, ast.KindImportEqualsDeclaration: true,
	ast.KindExportDeclaration: true, ast.KindExportAssignment: true, ast.KindTypeAliasDeclaration: true,
}

// parsedScript parses a JavaScript or TypeScript file; nil for another file, an unreadable one and one with syntax
// errors.
func parsedScript(file string) *ast.SourceFile {
	if !contextScriptFile.MatchString(file) {
		return nil
	}
	raw, err := observed.ReadFile(file)
	if err != nil {
		return nil
	}
	contents := system.DecodeUTF8(raw)
	normalized := tspath.NormalizePath(file)
	scriptKind := core.GetScriptKindFromFileName(strings.ToLower(normalized))
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: normalized, Path: tspath.Path(normalized)},
		contents, scriptKind)
	if source == nil || len(source.Diagnostics()) > 0 {
		return nil
	}
	return source
}

// requestedLines are the lines findings name, per file.
func requestedLines(findings []*jsv.Object) (map[string]map[float64]bool, []string) {
	lines := map[string]map[float64]bool{}
	var files []string
	for _, finding := range findings {
		file, _ := finding.String("file")
		line, _ := finding.Number("line")
		if file == "" || line == 0 {
			continue
		}
		if lines[file] == nil {
			lines[file] = map[float64]bool{}
			files = append(files, file)
		}
		lines[file][line] = true
	}
	return lines, files
}

// sourceToken is one token of ts.Node.getChildren: ended says that it closes a statement, as endsStatement does.
type sourceToken struct {
	start, end int
	kind       ast.Kind
	ended      bool
}

// sourceTokens are the file's tokens in source order: the leaf nodes, and what ts.Node.getChildren scans between them.
func sourceTokens(source *ast.SourceFile) []sourceToken {
	contents := source.Text()
	gaps := scanner.NewScanner()
	gaps.SetText(contents)
	// Node's getChildren scans the gaps in the standard variant, so `</` is two tokens in a .tsx file too.
	gaps.SetSkipTrivia(true)
	var tokens []sourceToken
	var owners []*ast.Node
	add := func(start, end int, kind ast.Kind) {
		ended := false
		for index := len(owners) - 1; index >= 0 && owners[index].End() == end && !ended; index-- {
			ended = statementTerminators[owners[index].Kind]
		}
		tokens = append(tokens, sourceToken{start, end, kind, ended})
	}
	scanGap := func(from, to int) {
		if from >= to {
			return
		}
		gaps.ResetPos(from)
		for kind := gaps.Scan(); kind != ast.KindEndOfFile && gaps.TokenStart() < to; kind = gaps.Scan() {
			add(gaps.TokenStart(), gaps.TokenEnd(), kind)
		}
	}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node.Kind <= ast.KindLastToken {
			start := node.Pos()
			if node.Kind != ast.KindJsxText {
				start = scanner.GetTokenPosOfNode(node, source, false)
			}
			add(start, node.End(), node.Kind)
			return
		}
		owners = append(owners, node)
		position := node.Pos()
		node.ForEachChild(func(child *ast.Node) bool {
			if !tsx.IsReparsed(child) {
				scanGap(position, child.Pos())
				visit(child)
				position = max(position, child.End())
			}
			return false
		})
		scanGap(position, node.End())
		owners = owners[:len(owners)-1]
	}
	visit(source.AsNode())
	return tokens
}

// normalizedRow is the fingerprint text of one line made of whole tokens.
func normalizedRow(contents string, from, to int, tokens []sourceToken) (string, bool) {
	next := from
	row := []any{}
	var last *sourceToken
	for index := range tokens {
		token := &tokens[index]
		if token.start >= to {
			break
		}
		if token.end <= token.start {
			continue
		}
		// A token that spans lines, or unknown text such as a comment, keeps its exact-text fingerprint.
		if token.start < next || token.end > to || jskit.Trim(contents[next:token.start]) != "" {
			return "", false
		}
		row = append(row, contents[token.start:token.end])
		next = token.end
		last = token
	}
	if last == nil || jskit.Trim(contents[next:to]) != "" {
		return "", false
	}
	if last.ended && last.kind == ast.KindSemicolonToken {
		row = row[:len(row)-1]
	}
	// An omitted semicolon may continue an expression onto the next line instead of ending a statement.
	return baselineTokensPrefix + jsv.MustStringify([]any{last.ended, row}, 0), true
}

func (c *Context) normalizedBaselineLines(findings []*jsv.Object) func(string, jsv.Value) (string, bool) {
	requested, files := requestedLines(findings)
	normalized := map[string]map[float64]string{}
	for _, file := range files {
		source := parsedScript(file)
		if source == nil {
			continue
		}
		contents, starts := source.Text(), source.ECMALineMap()
		tokens := sourceTokens(source)
		rows := map[float64]string{}
		for line := range requested[file] {
			if line != float64(int(line)) || line < 1 || int(line) > len(starts) {
				continue
			}
			from, to := int(starts[int(line)-1]), len(contents)
			if int(line) < len(starts) {
				to = int(starts[int(line)])
			}
			if from >= to {
				continue
			}
			first := sort.Search(len(tokens), func(index int) bool { return tokens[index].end > from })
			if fingerprint, ok := normalizedRow(contents, from, to, tokens[first:]); ok {
				rows[line] = fingerprint
			}
		}
		normalized[file] = rows
	}
	return func(file string, line jsv.Value) (string, bool) {
		number, _ := line.(float64)
		fingerprint, ok := normalized[file][number]
		return fingerprint, ok
	}
}

// baselineContexts is createContextFingerprintReader over the findings' lines: the fingerprint of a finding in an
// absolute file, "" for none. Requested lines of one statement are told apart by their order in it.
func (c *Context) baselineContexts(findings []*jsv.Object) func(string, *jsv.Object) string {
	type placedLine struct {
		source    *ast.SourceFile
		statement *ast.Node
		names     []string
		ordinal   int
	}
	requested, files := requestedLines(findings)
	placed := map[string]map[float64]placedLine{}
	for _, file := range files {
		source := parsedScript(file)
		if source == nil {
			continue
		}
		names := finish.IndexDeclarationPaths(source, requested[file])
		lines := make([]float64, 0, len(requested[file]))
		for line := range requested[file] {
			lines = append(lines, line)
		}
		slices.Sort(lines)
		ordinals := map[*ast.Node]int{}
		rows := map[float64]placedLine{}
		for _, line := range lines {
			offset, ok := firstNonBlankOffset(source, int(line))
			if !ok || line != float64(int(line)) {
				continue
			}
			statement := innermostStatement(source, offset)
			if statement == nil {
				continue
			}
			rows[line] = placedLine{source, statement, names[line], ordinals[statement]}
			ordinals[statement]++
		}
		placed[file] = rows
	}
	return func(file string, finding *jsv.Object) string {
		line, _ := finding.Number("line")
		found, ok := placed[file][line]
		if !ok {
			return ""
		}
		column, hasColumn := finding.Number("column")
		if column != float64(int(column)) {
			hasColumn = false
		}
		return contextFingerprint(found.source,
			fingerprintedStatement{statement: found.statement, ordinal: found.ordinal, names: found.names},
			requestedPosition{line: int(line), column: int(column), hasColumn: hasColumn})
	}
}
