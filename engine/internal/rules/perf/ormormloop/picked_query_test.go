package ormormloop

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestPickedFactoryRead(t *testing.T) {
	const query = "await (tx || db.replicaNode())(table).where(filter).first('*')"
	const body = `
		import type { Knex } from 'knex';
		type Store = {findOne: (filter: object, tx?: Knex) => Promise<object>};
		export const build = (db: Knex, table: string, overrides?: Partial<Store>): Store => ({
			findOne: async (filter, tx) => {
				try { const item = QUERY; return item; }
				catch (error) { throw error; }
			},
			...(overrides || {})
		});`
	const factory = `
		import { build } from './store';
		export type Rows = ReturnType<typeof rows>;
		export const rows = (db: any) => {
			const store = build(db, 'items');
			return store;
		};`
	const caller = `
		import type { Rows } from './factory';
		type Deps = { items: Pick<Rows, 'findOne'> };
		async function load({items}: Deps, ids: string[]) {
			for (const id of ids) await items.findOne({id});
		}`
	for _, example := range []struct {
		name, store, invocation, consumer string
		want                              int
	}{
		{"Knex read", body, factory, caller, 1},
		{"renamed import", strings.ReplaceAll(strings.Replace(body, "{ Knex }", "{ Knex as Client }", 1), ": Knex", ": Client"), factory, caller, 1},
		{"missing module with augmentation", body + "\ndeclare module 'knex' {namespace Knex {interface QueryInterface {}}}", factory, caller, 1},
		{"nonrepeated", body, factory, strings.Replace(caller, "for (const id of ids)", "const id = ids[0];", 1), 0},
		{"shadowed client type", strings.Replace(body, "import type { Knex } from 'knex';", "type Knex = any;", 1), factory, caller, 0},
		{"ambiguous overload", body, strings.Replace(factory, "import { build } from './store';", "declare function build(db: any, table: string): any;", 1), caller, 0},
		{"same signature in memory", strings.Replace(body, "QUERY", "cache.get(filter)", 1), factory, caller, 0},
		{"nested callback", strings.Replace(body, "QUERY", "async () => QUERY", 1), factory, caller, 0},
		{"lazy builder", strings.Replace(body, "QUERY", strings.TrimPrefix(query, "await "), 1), factory, caller, 0},
		{"cache first", strings.Replace(body, "try {", "if (cached) return cached; try {", 1), factory, caller, 0},
		{"shadowed Pick", body, factory, "type Pick<T, K> = any;" + caller, 0},
		{"shadowed ReturnType", body, "type ReturnType<T> = any;" + factory, caller, 0},
		{"other module", strings.Replace(body, "'knex'", "'memory'", 1), factory, caller, 0},
		{"override", body, strings.Replace(factory, "'items'", "'items', {findOne: async () => ({})}", 1), caller, 0},
		{"assigned override", body, strings.Replace(factory, "return store;", "store.findOne = readFromCache; return store;", 1), caller, 0},
	} {
		t.Run(example.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"store.ts":   strings.Replace(example.store, "QUERY", query, 1),
				"factory.ts": example.invocation,
				"main.ts":    example.consumer,
			})
			main := project.File(t, "main.ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, main, "perf")
			var reports int
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				if report.RuleID == "orm-query-in-loop" {
					reports++
				}
			}
			CheckOrmQuery(testprogram.Find(main, ast.IsCallExpression), context)
			if reports != example.want {
				t.Fatalf("got %d findings, want %d", reports, example.want)
			}
		})
	}
}
