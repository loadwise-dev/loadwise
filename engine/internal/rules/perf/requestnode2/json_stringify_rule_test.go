package requestnode2

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestTinyConstantLiteralNodeLimit(test *testing.T) {
	for _, example := range []struct {
		source string
		tiny   bool
	}{
		{"[1,2,3,4,5,6,7]", true},
		{"[1,2,3,4,5,6,7,8]", false},
		{"{['']: [1,2,3,4,5,6]}", true},
		{"{['']: [1,2,3,4,5,6,7]}", false},
		{"{[dynamic]: false}", false},
		{"[1,,2]", false},
		{"true", false},
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/literal.ts", Path: "/literal.ts"}, "("+example.source+");", core.ScriptKindTS)
		expression := file.Statements.Nodes[0].Expression()
		if got := isTinyConstantLiteral(expression); got != example.tiny {
			test.Errorf("isTinyConstantLiteral(%s) = %v, want %v", example.source, got, example.tiny)
		}
	}
}

func TestStringifyControlFlow(test *testing.T) {
	for _, example := range []struct {
		source                       string
		setup, escaping, endingCatch bool
	}{
		{"for (let value = JSON.stringify(x);;);", true, false, false},
		{"for (let value of JSON.stringify(x)) {}", true, false, false},
		{"for (;;) throw JSON.stringify(x);", false, true, false},
		{"for (;;) try { throw JSON.stringify(x); } catch {}", false, false, false},
		{"for (;;) try {} catch { JSON.stringify(x); return; }", false, false, true},
		{"for (;;) try {} catch { if (retry) continue; JSON.stringify(x); return; }", false, false, false},
		{"items.map(async item => { throw JSON.stringify(item); });", false, false, false},
		{"items.map(item => { throw JSON.stringify(item); });", false, true, false},
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/loop.ts", Path: "/loop.ts"}, example.source, core.ScriptKindTS)
		var call *ast.Node
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) && tsx.Text(file, node.Expression()) == "JSON.stringify" {
				call = node
			}
		})
		if call == nil {
			test.Fatalf("missing stringify call in %s", example.source)
		}
		loop := requestsql.EnclosingLoop(call)
		if loop == nil {
			test.Fatalf("missing loop in %s", example.source)
		}
		if runsOncePerLoop(call, loop) != example.setup || isEscapingThrow(call, loop) != example.escaping || inLoopEndingCatch(call, loop) != example.endingCatch {
			test.Errorf("unexpected loop control flow in %s", example.source)
		}
	}
}
