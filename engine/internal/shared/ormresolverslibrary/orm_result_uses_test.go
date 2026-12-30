package ormresolverslibrary

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestExistenceUseChecksBooleanBinding(t *testing.T) {
	for _, example := range []struct {
		name, setup, params, test, want string
	}{
		{"global", "", "", "Boolean(row)", "existsBy"},
		{"unrelated", "function other(Boolean: unknown) {}", "", "Boolean(row)", "existsBy"},
		{"parameter", "", "Boolean: (row: any) => string", "Boolean(row)", ""},
		{"local", "function Boolean(row: any) { return row.title }", "", "Boolean(row)", ""},
		{"negation", "", "Boolean: unknown", "!!row", "existsBy"},
		{"comparison", "", "Boolean: unknown", "row != null", "existsBy"},
	} {
		t.Run(example.name, func(t *testing.T) {
			source := "export {}; " + example.setup + " async function check(" + example.params +
				") { const row = await users.findOneBy({ id: 1 }); return " + example.test + "; }"
			project := testprogram.New(t, map[string]string{"users.ts": source})
			for _, node := range tsx.Preorder(project.File(t, "users.ts")) {
				if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) {
					got := ExistenceUse(node, queryloopsquery.AwaitedResult(node), "findOneBy", project.Checker)
					if got != example.want {
						t.Errorf("existence method = %q, want %q", got, example.want)
					}
					return
				}
			}
			t.Fatal("missing query")
		})
	}
}
