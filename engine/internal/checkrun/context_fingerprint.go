package checkrun

import (
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const contextFingerprintVersion = "context-v3"

var contextScriptFile = regexp.MustCompile(`(?i)\.[cm]?[jt]sx?$`)

var contextClosingTokens = map[string]bool{
	")": true,
	"]": true,
	"}": true,
	">": true,
}

func contextHashOf(realFile string, line int, column int, hasColumn bool) string {
	if !contextScriptFile.MatchString(realFile) {
		return ""
	}
	raw, err := observed.ReadFile(realFile)
	if err != nil {
		return ""
	}
	scriptKind := core.GetScriptKindFromFileName(realFile)
	if scriptKind == core.ScriptKindUnknown {
		return ""
	}
	normalized := tspath.NormalizePath(realFile)
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{
		FileName: normalized,
		Path:     tspath.Path(normalized),
	}, string(raw), scriptKind)
	if source == nil || len(source.Diagnostics()) > 0 {
		return ""
	}
	offset, ok := firstNonBlankOffset(source, line)
	if !ok {
		return ""
	}
	statement := innermostStatement(source, offset)
	if statement == nil {
		return ""
	}
	names := finish.IndexDeclarationPaths(source, map[float64]bool{float64(line): true})[float64(line)]
	return contextFingerprint(source, fingerprintedStatement{statement: statement, names: names},
		requestedPosition{line: line, column: column, hasColumn: hasColumn})
}

// fingerprintedStatement is the statement that holds a requested line, with what tells it apart from its likes.
type fingerprintedStatement struct {
	statement *ast.Node
	// ordinal counts the requested lines of one statement.
	ordinal int
	// names are the declarations that enclose the line.
	names []string
}

// requestedPosition is the line, and the column when one is known, a fingerprint is asked for.
type requestedPosition struct {
	line, column int
	hasColumn    bool
}

// contextFingerprint is fingerprintAt for a statement's ordinal-th requested line.
func contextFingerprint(source *ast.SourceFile, found fingerprintedStatement, position requestedPosition) string {
	diagOffset, hasDiag := diagnosticOffset(source, position.line, position.column, position.hasColumn)
	tokens := statementTokens(source, found.statement, diagOffset, hasDiag)
	parts := make([]string, 0, len(found.names)+5)
	parts = append(parts, contextFingerprintVersion)
	parts = append(parts, found.names...)
	parts = append(parts, "\x00", strings.Join(tokens, " "), "\x00", strconv.Itoa(found.ordinal))
	return finish.HashParts(parts...)
}

func firstNonBlankOffset(source *ast.SourceFile, line int) (int, bool) {
	starts := source.ECMALineMap()
	if line < 1 || line > len(starts) {
		return 0, false
	}
	text := source.Text()
	offset := int(starts[line-1])
	for offset < len(text) && (text[offset] == ' ' || text[offset] == '\t') {
		offset++
	}
	return offset, true
}

func innermostStatement(source *ast.SourceFile, offset int) *ast.Node {
	var found *ast.Node
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		start := scanner.GetTokenPosOfNode(node, source, false)
		if offset < start || offset >= node.End() {
			return false
		}
		if ast.IsStatement(node) && node.Kind != ast.KindBlock {
			found = node
		}
		node.ForEachChild(visit)
		return false
	}
	source.AsNode().ForEachChild(visit)
	return found
}

func blockRanges(source *ast.SourceFile, statement *ast.Node, diagOffset int, hasDiag bool) [][2]int {
	var ranges [][2]int
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		start := scanner.GetTokenPosOfNode(node, source, false)
		holdsDiag := hasDiag && diagOffset >= start && diagOffset < node.End()
		if node.Kind == ast.KindBlock && !holdsDiag {
			ranges = append(ranges, [2]int{start, node.End()})
			return false
		}
		node.ForEachChild(visit)
		return false
	}
	statement.ForEachChild(visit)
	return ranges
}

func literalRescans(source *ast.SourceFile, statement *ast.Node) (map[int]bool, map[int]bool) {
	regexps := make(map[int]bool)
	templates := make(map[int]bool)
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		start := scanner.GetTokenPosOfNode(node, source, false)
		switch node.Kind {
		case ast.KindRegularExpressionLiteral:
			regexps[start] = true
		case ast.KindTemplateMiddle, ast.KindTemplateTail:
			templates[start] = true
		}
		node.ForEachChild(visit)
		return false
	}
	visit(statement)
	return regexps, templates
}

func diagnosticOffset(source *ast.SourceFile, line, column int, hasColumn bool) (int, bool) {
	if !hasColumn || column < 1 {
		return 0, false
	}
	starts := source.ECMALineMap()
	if line < 1 || line > len(starts) {
		return 0, false
	}
	lineEnd := len(source.Text())
	if line < len(starts) {
		lineEnd = int(starts[line])
	}
	// The column counts UTF-16 code units, the offsets here count bytes.
	offset, text := int(starts[line-1]), source.Text()
	for units := column - 1; units > 0 && offset < lineEnd; {
		character, size := utf8.DecodeRuneInString(text[offset:])
		units -= utf16.RuneLen(character)
		offset += size
	}
	return offset, true
}

func withoutTrailingCommas(tokens []string) []string {
	out := make([]string, 0, len(tokens))
	for i, tok := range tokens {
		if tok == "," {
			next := ""
			if i+1 < len(tokens) {
				next = tokens[i+1]
			}
			if contextClosingTokens[next] {
				continue
			}
		}
		out = append(out, tok)
	}
	return out
}

func statementTokens(source *ast.SourceFile, statement *ast.Node, diagOffset int, hasDiag bool) []string {
	text := source.Text()
	blocks := blockRanges(source, statement, diagOffset, hasDiag)
	regexps, templates := literalRescans(source, statement)
	end := statement.End()
	startPos := scanner.GetTokenPosOfNode(statement, source, false)
	// The standard variant, as Node's scanner: JSX scans as operators and words.
	scan := scanner.NewScanner()
	scan.SetText(text)
	scan.SetSkipTrivia(true)
	scan.ResetPos(startPos)
	var tokens []string
	for kind := scan.Scan(); kind != ast.KindEndOfFile && scan.TokenStart() < end; kind = scan.Scan() {
		start := scan.TokenStart()
		var elided *[2]int
		for i := range blocks {
			if start >= blocks[i][0] && start < blocks[i][1] {
				elided = &blocks[i]
				break
			}
		}
		if elided != nil {
			tokens = append(tokens, "{}")
			scan.ResetPos(elided[1])
			continue
		}
		tok := kind
		if (kind == ast.KindSlashToken || kind == ast.KindSlashEqualsToken) && regexps[start] {
			tok = scan.ReScanSlashToken()
		} else if kind == ast.KindCloseBraceToken && templates[start] {
			tok = scan.ReScanTemplateToken(false)
		}
		if tok == ast.KindSemicolonToken && scan.TokenEnd() >= end {
			continue
		}
		tokens = append(tokens, text[scan.TokenStart():scan.TokenEnd()])
	}
	return withoutTrailingCommas(tokens)
}
