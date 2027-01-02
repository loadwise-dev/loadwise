package callsyntax

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestCalleeNameExtractsIdentifiersAndProperties(t *testing.T) {
	source := parser.ParseSourceFile(
		ast.SourceFileParseOptions{FileName: "/a.ts", Path: tspath.Path("/a.ts")},
		"foo(); obj.bar(); (baz as any)(); (() => 1)();",
		core.ScriptKindTS,
	)
	var got []string
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if node.Kind == ast.KindCallExpression {
			name, ok := CalleeName(node, nil)
			if ok {
				got = append(got, name)
			} else {
				got = append(got, "<none>")
			}
		}
		node.ForEachChild(func(child *ast.Node) bool {
			visit(child)
			return false
		})
	}
	visit(source.AsNode())
	want := []string{"foo", "bar", "baz", "<none>"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("index %d: got %q, want %q", i, got[i], want[i])
		}
	}
}
