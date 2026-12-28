package ormcartesian2

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestDrizzleReturnedRowCount(t *testing.T) {
	const client = `export interface PgDatabase {
		select(projection?: object): {from(source: object): Query}
	}
	interface Query extends Promise<unknown[]> {limit(n: number): Query}`
	const header = `import type {PgDatabase} from "drizzle-orm/pg-core/db";
		async function load(db: PgDatabase, users: object) {`
	for _, sample := range []struct {
		body string
		want bool
	}{
		{"const rows = await db.select().from(users); return rows.length", true},
		{"const rows = await db.select().from(users); for(const row of rows) use(row); return rows.length", false},
		{"const rows = await db.select().from(users).limit(10); return rows.length", false},
		{"const rows = await db.select({n: count()}).from(users); return rows.length", false},
	} {
		t.Run(sample.body, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"node_modules/drizzle-orm/pg-core/db.d.ts": client,
				"main.ts": header + sample.body + "}",
			})
			main := project.File(t, "main.ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, main, "perf")
			var count int
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				if report.RuleID == "orm-count-materialization" {
					count++
				}
			}
			tsx.ForEachDescendant(main.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) {
					checkRowReadsAfterExistence(context, node)
				}
			})
			if count > 1 || (count == 1) != sample.want {
				t.Fatalf("got %d count findings, expected finding = %t", count, sample.want)
			}
		})
	}
}
