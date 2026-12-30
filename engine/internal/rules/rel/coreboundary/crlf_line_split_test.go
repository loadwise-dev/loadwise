package coreboundary

import (
	"testing"

	boundary "github.com/loadwise-dev/loadwise/engine/internal/shared/coreboundary"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseCrlfSource(source string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/lines.ts", Path: "/lines.ts"}, source, core.ScriptKindTS)
}

func crlfTestExpression(source string) *ast.Node {
	return parseCrlfSource(source).Statements.Nodes[0].Expression()
}

func TestCrlfStringAndRegexLiterals(test *testing.T) {
	scan := &boundary.Scan{}
	malformed := ast.NewNodeFactory(ast.NodeFactoryHooks{}).NewRegularExpressionLiteral("missing", 0)
	if endAnchoredRegex(malformed, scan, 0) {
		test.Error("missing regexp delimiters")
	}
	for source, want := range map[string]string{"'x'": "x", "''": "", "'a\\r'": "", "('🦊' as string)": "🦊", "42": ""} {
		if got := lineLiteral(crlfTestExpression(source), scan); got != want {
			test.Errorf("lineLiteral(%s) = %q, want %q", source, got, want)
		}
	}
	for source, want := range map[string]bool{"/^word$/": true, "/你好$/iu": true, "/a$/m": false, "/a$/s": false, "/a.+$/": false, "/^$/": false, "/notEnd/": false} {
		if got := endAnchoredRegex(crlfTestExpression(source), scan, 0); got != want {
			test.Errorf("endAnchoredRegex(%s) = %v, want %v", source, got, want)
		}
	}
}

func TestCrlfEncoding(test *testing.T) {
	for source, want := range map[string]string{
		"read(path)":                                       "buffer",
		"read(path, null)":                                 "buffer",
		"read(path, '')":                                   "buffer",
		"read(path, 'UTF-8')":                              "text",
		"read(path, { encoding:'UCS-2' })":                 "text",
		"read(path, { encoding:'base64' })":                "",
		"read(path, { __proto__:null })":                   "",
		"read(path, { encoding:'ascii', encoding:'hex' })": "",
	} {
		if got := readEncoding(crlfTestExpression(source), nil); got != want {
			test.Errorf("readEncoding(%s) = %q, want %q", source, got, want)
		}
	}
	if isTextEncoding(" utf8") || !isTextEncoding("BiNaRy") {
		test.Error("encoding names are case insensitive without trimming")
	}
}

func TestCrlfLimitAndIndex(test *testing.T) {
	for text, want := range map[string]int{"0": 0, "1.9": 1, "4294967296": 0, "4294967297": 1, "1e30": 0, "1e309": 0, "0x10": 16} {
		if got := splitLimit(text); got != want {
			test.Errorf("splitLimit(%s) = %d, want %d", text, got, want)
		}
	}
	scan := &boundary.Scan{}
	for source, want := range map[string]string{"'0'": "0", "'01'": "", "'-1'": "", "0.5": "", "1e2": "100", "1e21": "", "9007199254740993": "9007199254740992"} {
		if got := fixedIndex(crlfTestExpression(source), scan); got != want {
			test.Errorf("fixedIndex(%s) = %q, want %q", source, got, want)
		}
	}
}

func TestCrlfNewlineSplit(test *testing.T) {
	for source, want := range map[string]bool{
		"text.trimEnd().toString()['split']('\\n',1)": true,
		"text.split('\\n',4294967296)":                false,
		"text.split('\\n',4294967297)":                true,
		"text.toString('utf8').split('\\n')":          false,
		"text.split('\\r\\n')":                        false,
	} {
		file := parseCrlfSource(source)
		var receiver *ast.Node
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsIdentifier(node) && node.Text() == "text" {
				receiver = node
			}
		})
		got := newlineSplit(receiver, &boundary.Scan{SourceFile: file}) != nil
		if got != want {
			test.Errorf("newlineSplit(%s) = %v, want %v", source, got, want)
		}
	}
}

func TestCrlfAssignmentOrder(test *testing.T) {
	file := parseCrlfSource("arr.fill('x'); if (ready) { run(); } else fallback(); end();")
	statements := tsx.Statements(file.AsNode())
	first, branch, last := statements[0], statements[1], statements[2]
	inside := tsx.Statements(branch.AsIfStatement().ThenStatement)[0]
	alternate := branch.AsIfStatement().ElseStatement
	if !isEarlierStatement(first, last) || isEarlierStatement(first, inside) || isEarlierStatement(last, first) {
		test.Error("only preceding siblings should establish direct order")
	}
	if !replacementPrecedesUse(first, inside) || !replacementPrecedesUse(first, alternate) || replacementPrecedesUse(inside, alternate) || replacementPrecedesUse(inside, last) {
		test.Error("an outer replacement dominates both branches but one branch does not dominate another")
	}
}
