package schemadrizzle

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestDrizzleColumnsFromSpreadAndCallbackAreRead(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/drizzle-orm/package.json":       `{"name":"drizzle-orm","version":"0.44.0"}`,
		"node_modules/drizzle-orm/pg-core/index.d.ts": "export declare const pgTable: any;\nexport declare const integer: any;\nexport declare const timestamp: any;\n",
		"shared.ts": "import { timestamp } from 'drizzle-orm/pg-core';\n" +
			"export const timestamps = { at: timestamp() };\n",
		"schema.ts": "import { pgTable, integer } from 'drizzle-orm/pg-core';\nimport { timestamps } from './shared';\n" +
			"export const spread = pgTable('spread', { ...timestamps, userId: integer() });\n" +
			"export const callback = pgTable('callback', (t) => ({ userId: t.integer() }));\n" +
			"declare const unknown: any;\nexport const opaque = pgTable('opaque', { ...unknown, userId: integer() });\n",
	})
	complete := map[string]bool{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			if table := DrizzleTableFromCall(node, project.Checker); table != nil {
				complete[table.Name] = *table.Complete && table.Columns.Has("userId")
			}
		}
		node.ForEachChild(func(child *ast.Node) bool { visit(child); return false })
	}
	visit(project.File(t, "schema.ts").AsNode())
	for name, want := range map[string]bool{"spread": true, "callback": true, "opaque": false} {
		if got, ok := complete[name]; !ok || got != want {
			t.Errorf("%s: read=%v complete=%v, want %v", name, ok, got, want)
		}
	}
}
