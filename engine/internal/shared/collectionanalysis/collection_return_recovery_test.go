package collectionanalysis

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestReturnedExpressionsExcludeInvalidNestedReturns(t *testing.T) {
	// These constructs are rejected by the checker, but their returns can
	// survive parsing even when there are no syntax diagnostics.
	for _, extra := range []string{"", "const broken = ;"} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/nested.ts", Path: "/nested.ts"}, `
			function rows() {
				namespace Inner { return namespaceValue; }
				class Item { static { return staticValue; } }
				`+extra+`
				return outerValue;
			}
		`, core.ScriptKindTS)
		if (len(file.Diagnostics()) > 0) != (extra != "") {
			t.Fatalf("unexpected parser diagnostics for %q", extra)
		}
		function := tsx.Statements(file.AsNode())[0]
		returns := 0
		var count func(*ast.Node)
		count = func(node *ast.Node) {
			if ast.IsReturnStatement(node) {
				returns++
			}
			tsx.ForEachChild(node, count)
		}
		count(function)
		if returns != 3 {
			t.Fatalf("expected three parsed returns, got %d", returns)
		}
		values := ReturnedExpressions(function)
		if len(values) != 1 || tsx.Text(file, values[0]) != "outerValue" {
			t.Fatalf("nested return escaped its scope for %q", extra)
		}
	}
}
