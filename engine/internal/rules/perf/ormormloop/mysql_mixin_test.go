package ormormloop

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestMySQLMixinQueries(t *testing.T) {
	const mixins = `
		type Constructor = new (...args: any[]) => {};
		declare function QueryableBase<T extends Constructor>(base: T): {
			new (...args: any[]): { query(sql: string | {sql: string, values: unknown[]}, values?: unknown[], cb?: Function): any };
		} & T;
		declare function ExecutableBase<T extends Constructor>(base: T): {
			new (...args: any[]): { execute(sql: string, values: number[]): Promise<unknown> };
		} & T;
		declare class Client {}
		export class Pool extends QueryableBase(ExecutableBase(Client)) {}
		export class PoolConnection extends Pool {}`
	project := testprogram.New(t, map[string]string{
		"node_modules/mysql2/index.d.ts": mixins,
		"node_modules/cache/index.d.ts":  mixins,
		"main.ts": `import type {Pool, PoolConnection} from "mysql2";
			import type {Pool as Cache} from "cache";
			async function read(pool: Pool, conn: PoolConnection, cache: Cache, ids: number[]) {
				const sql = "SELECT id FROM items WHERE id = ?";
				for (const id of ids) {
					pool.query(sql, [id], () => {});
					await conn.execute(sql, [id]);
					await cache.query(sql, [id]);
					await pool.query("SELECT id FROM items WHERE id IN (?)", [id]);
					await pool.query("SELECT id FROM items WHERE id IN (?)", [ids]);
					const keys = [id, id + 1] as const;
					await pool.query("SELECT ?? FROM items WHERE id IN (?)", ["id", keys]);
					const params = [id, ids];
					await pool.query("SELECT id FROM items WHERE tenant IN (?) AND id IN (?)", params);
					await pool.query("SELECT id FROM items WHERE tenant = ? AND id IN (?)", [id, ids]);
					await pool.query({sql: "SELECT id FROM items WHERE id IN (?)", values: [[id, id + 1]]});
					await pool.query("INSERT INTO items VALUES ?", [[[id], [id + 1]]]);
					await pool.query("INSERT INTO items VALUES ?", [id]);
				}
				await Promise.all(ids.map(id => pool.query(sql, [id])));
			}`,
	})
	main := project.File(t, "main.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, main, "perf")
	var findings []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.RuleID == "orm-query-in-loop" {
			findings = append(findings, testprogram.Text(main, tsx.Parent(tsx.Parent(report.Node))))
		}
	}
	tsx.ForEachDescendant(main.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			CheckOrmQuery(node, context)
		}
	})
	want := []string{
		"pool.query(sql, [id], () => {})",
		"conn.execute(sql, [id])",
		`pool.query("SELECT id FROM items WHERE id IN (?)", [id])`,
		`pool.query("INSERT INTO items VALUES ?", [id])`,
		"pool.query(sql, [id])",
	}
	if !slices.Equal(findings, want) {
		t.Fatalf("mysql2 loop methods = %v", findings)
	}
}
