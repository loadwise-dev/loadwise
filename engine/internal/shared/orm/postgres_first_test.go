package orm

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/collectionsdatastores"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestPostgresJsLoopLookup(t *testing.T) {
	const byID = "sql`SELECT id FROM people WHERE id = ${id}`"
	const byAccount = "sql`SELECT id FROM accounts WHERE id = ${id}`"
	const interpolated = "`account: ${await " + byAccount + "}`"
	const nestedFragment = "sql`SELECT * FROM invoices WHERE account_id IN (${" + byID + "})`"
	const byOwner = "sql`select * from app.people where owner_id = ${item.ownerId};`"
	const source = `import postgres from "postgres";
		const sql = postgres();
		declare const other: (text: TemplateStringsArray, ...args: unknown[]) => Promise<unknown>;
		async function lookup(ids: number[], items: {ownerId: number}[], fixed: number) {
			for (const id of ids) {
				await ` + byID + `;
				const label = ` + interpolated + `;
				await ` + nestedFragment + `;
				const fragment = ` + byID + `;
				await other` + "`SELECT id FROM people WHERE id = ${id}`" + `;
				await sql` + "`SELECT id FROM people WHERE id = ${fixed}`" + `;
				await sql` + "`SELECT id FROM people WHERE id = ANY(${ids})`" + `;
				await sql` + "`SELECT id FROM people WHERE id = ${id} FOR UPDATE`" + `;
				await sql` + "`DELETE FROM people WHERE id = ${id}`" + `;
			}
			for (const item of items) await ` + byOwner + `;
			for (const id of [1, 2]) await ` + byID + `;
			const id = fixed;
			await ` + byID + `;
		}`
	project := testprogram.New(t, map[string]string{
		"node_modules/postgres/index.d.ts": `
			export interface Sql { (template: TemplateStringsArray, ...args: unknown[]): Promise<{id: number}[]> }
			export default function postgres(): Sql;
		`,
		"people.ts": source,
	})
	file := project.File(t, "people.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
	var reports []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.RuleID == "pg-query-in-loop" {
			reports = append(reports, tsx.Text(file, tsx.Parent(report.Node)))
		}
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsTaggedTemplateExpression(node) {
			CheckPostgresJsTemplate(context, node)
		}
	}
	if !slices.Equal(reports, []string{byID, byAccount, byOwner}) {
		t.Errorf("loop lookups = %q", reports)
	}
}

func TestPostgresFirstRowAtZero(t *testing.T) {
	const source = `
		import { Pool } from "pg";
		import postgres from "postgres";
		const sql = postgres();
		async function list(pool: Pool, index: number) {
			const first = (await pool.query("SELECT id FROM people ORDER BY id")).rows.at(0);
			const indexed = (await pool.query("SELECT id FROM people")).rows[0];
			const optionalRows = (await pool.query("SELECT id FROM people")).rows?.at(0)?.id;
			const optionalMethod = (await pool.query("SELECT id FROM people")).rows.at?.(0);
			const optionalCustom = (await pool.query("SELECT id FROM archive")).rows?.at(0);
			const optionalLast = (await pool.query("SELECT id FROM people")).rows?.at(-1);
			(await pool.query("SELECT id FROM people")).rows?.at(0);
			const last = (await pool.query("SELECT id FROM people")).rows.at(-1);
			const chosen = (await pool.query("SELECT id FROM people")).rows.at(index);
			const limited = (await pool.query("SELECT id FROM people LIMIT 1")).rows.at(0);
			const custom = (await pool.query("SELECT id FROM archive")).rows.at(0);
			(await pool.query("SELECT id FROM people")).rows.at(0);
			(await pool.query("SELECT id FROM people")).rows.at(0)!.id = 1;
	` + "const tagged = (await sql`SELECT id FROM people`).at(0)?.id;\n" +
		"const optionalTagged = (await sql`SELECT id FROM people`)?.at(0);\n" +
		"const optionalBounded = (await sql`SELECT id FROM people LIMIT 1`)?.at(0);\n" +
		"const bounded = (await sql`SELECT id FROM people LIMIT 1`).at(0);\n" +
		"const pinned = (await sql`SELECT id FROM people WHERE id = ${index}`).at(0);\n" +
		"void (await sql`SELECT id FROM people`).at(0);\n}"
	project := testprogram.New(t, map[string]string{
		"node_modules/pg/index.d.ts": `export class Pool {
			query(sql: "SELECT id FROM archive"): Promise<{rows: {at(index: number): unknown}}>;
			query(sql: string): Promise<{rows: {id: number}[]}>;
		}`,
		"node_modules/postgres/index.d.ts": `
			export interface Sql { (template: TemplateStringsArray, ...args: unknown[]): Promise<{id: number}[]> }
			export default function postgres(): Sql;
		`,
		"people.ts": source,
	})
	file := project.File(t, "people.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
	var reports []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.RuleID == "pg-first-materialization" {
			reports = append(reports, tsx.Text(file, tsx.Parent(report.Node)))
		}
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			collectionsdatastores.CheckPostgresCall(node, context)
		} else if ast.IsTaggedTemplateExpression(node) {
			CheckPostgresJsTemplate(context, node)
		}
	}
	want := []string{
		`(await pool.query("SELECT id FROM people ORDER BY id")).rows.at(0)`,
		`(await pool.query("SELECT id FROM people")).rows[0]`,
		`(await pool.query("SELECT id FROM people")).rows?.at(0)`,
		`(await pool.query("SELECT id FROM people")).rows.at?.(0)`,
		"(await sql`SELECT id FROM people`).at(0)",
		"(await sql`SELECT id FROM people`)?.at(0)",
	}
	if !slices.Equal(reports, want) {
		t.Errorf("first-row reads = %q, want %q", reports, want)
	}
}
