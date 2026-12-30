package ormormloop

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestKyselyQueriesGroupedByTable(t *testing.T) {
	const client = `export interface Kysely { selectFrom(table: string): SelectQueryBuilder }
	export interface SelectQueryBuilder {
		where(key: string, operator: string, value: unknown): SelectQueryBuilder;
		clearWhere(): SelectQueryBuilder;
		forNoKeyUpdate(): SelectQueryBuilder;
		execute(): Promise<unknown[]>;
	}`
	const source = `import type { Kysely } from "kysely";
	interface Group { table: string; id: number; ids: number[] }
	async function read(db: Kysely, groups: Group[], fixed: string, keys: Map<string, Set<number>>) {
		for (const [table, ids] of keys) {
			await db.selectFrom(table).where("id", "in", [...ids]).forNoKeyUpdate().execute();
		}
		for (const group of groups) {
			const table = group.table;
			const fixedAlias = fixed;
			const singleton = [group.id];
			await db.selectFrom(group.table).where("id", "in", group.ids).execute();
			await db.selectFrom(table).where("id", "in", group.ids).execute();
			await db.selectFrom(fixedAlias).where("id", "in", group.ids).execute();
			await db.selectFrom("rows").where("id", "in", group.ids).execute();
			await db.selectFrom(table).where("id", "=", group.id).execute();
			await db.selectFrom(table).where("id", "in", [group.id]).execute();
			await db.selectFrom(table).where("id", "in", singleton).execute();
			await db.selectFrom(table).where("id", "in", group.ids).clearWhere().execute();
		}
	}`
	project := testprogram.New(t, map[string]string{"main.ts": source, "node_modules/kysely/index.d.ts": client})
	main := project.File(t, "main.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, main, "perf")
	var contextual []bool
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.RuleID == "orm-query-in-loop" {
			contextual = append(contextual, report.ContextualReason != "")
		}
	}
	tsx.ForEachDescendant(main.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			CheckOrmQuery(node, context)
		}
	})
	want := []bool{true, true, true, false, false, false, false, false, false}
	if !slices.Equal(contextual, want) {
		t.Errorf("contextual reads = %v, want %v", contextual, want)
	}
}
