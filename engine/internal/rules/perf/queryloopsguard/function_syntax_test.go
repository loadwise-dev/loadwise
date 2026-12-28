package queryloopsguard

import (
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseSummarySource(text string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/src/test.ts", Path: "/src/test.ts"}, text, core.ScriptKindTS)
}

func TestFunctionLabelAndProjectSource(t *testing.T) {
	source := parseSummarySource("class Client { load() {} ['dynamic']() {} } const run = () => {}; const wrap = function named() {}; use(() => {}); declare function ambient(): void;")
	var labels []string
	for _, node := range tsx.Preorder(source) {
		if IsProjectFunction(node) {
			labels = append(labels, functionLabel(node))
		}
	}
	expected := []string{"Client.load", "Client.anonymous", "run", "named", "anonymous"}
	if !reflect.DeepEqual(labels, expected) {
		t.Fatalf("labels = %q, want %q", labels, expected)
	}
	if !nodeModulesPath.Test("C:\\src\\node_modules\\pkg\\index.ts") {
		t.Fatal("expected a Windows dependency path")
	}
	for _, name := range []string{"/src/node_modules/pkg/index.ts", "/src/a.d.ts"} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: "/src/test.ts"}, "", core.ScriptKindTS)
		if IsProjectSource(file) {
			t.Errorf("unexpected project source %q", name)
		}
	}
}

func TestSummaryReturnsAndLeaves(t *testing.T) {
	source := parseSummarySource("async function load() { const item = () => { return 9 }; if (ok) return; return await (a ? '猫' : b ? 2 : undefined); }")
	fn := tsx.Statements(source.AsNode())[0]
	hasConst := false
	forEachOwnNode(fn, func(node *ast.Node) {
		hasConst = hasConst || isConst(node)
	})
	if len(ReturnStatements(fn)) != 2 || fallsThrough(fn.Body()) || !hasConst {
		t.Fatal("expected two own returns, a final return and a local const")
	}
	expressions := ReturnedExpressions(fn)
	if len(expressions) != 1 {
		t.Fatalf("returned expressions = %d", len(expressions))
	}
	var leaves []string
	for _, leaf := range valueLeaves(expressions[0]) {
		if !isLiteralValue(leaf) {
			t.Errorf("unexpected non-literal %s", tsx.Text(source, leaf))
		}
		leaves = append(leaves, tsx.Text(source, leaf))
	}
	if !reflect.DeepEqual(leaves, []string{"'猫'", "2", "undefined"}) {
		t.Errorf("leaves = %q", leaves)
	}
}

func TestReturnedExpressionsLimit(t *testing.T) {
	for _, count := range []int{maxSummaryStatements, maxSummaryStatements + 1} {
		source := parseSummarySource("function run() {" + strings.Repeat(";", count) + "}")
		returns := ReturnedExpressions(source.Statements.Nodes[0])
		if (returns == nil) != (count > maxSummaryStatements) {
			t.Errorf("%d statements, got %#v", count, returns)
		}
	}
}
