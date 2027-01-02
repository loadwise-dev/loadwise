package perf

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestPerformanceHookOrder(t *testing.T) {
	sources := map[string]string{
		"route.ts": "import db from './db'; class Route { async load(rows: number[]) { for (const row of rows) { this.total = -row; await db.find(row) } return new Set(rows) } }",
		"view.tsx": "const render = () => <main>{rows.map(row => <span key={row.id} />)}</main>",
		"query.js": "function fetchRows() { return /** @type {Rows} */ (db.run(sql`SELECT 1`)) }",
	}
	project := testprogram.New(t, sources)
	for name := range sources {
		file := project.File(t, name)
		var expected, visited []*ast.Node
		dispatches := func(node *ast.Node) bool {
			return isBlockHookNode(node) || nodeHook(node) != "" || accepts(HookNode, node)
		}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if dispatches(node) {
				expected = append(expected, node)
			}
		})
		walkForHooks(file, func(node *ast.Node) {
			if dispatches(node) {
				visited = append(visited, node)
			}
		})
		if len(expected) < 2 || !slices.Equal(visited, expected) {
			t.Fatalf("%s changed hook traversal, got %d visits, expected %d", name, len(visited), len(expected))
		}
	}
}
