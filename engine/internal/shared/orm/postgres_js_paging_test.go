package orm

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestPostgresTemplatePageBindings(t *testing.T) {
	const handler = `
		import postgres from 'postgres';
		const sql = postgres();
		router.get('/people', async (req, res) => {
			const size = Number(req.query.size);
			const skip = Number(req.query.skip);
	` + "res.json(await sql`SELECT id FROM people /* ${1} LIMIT ${size} OFFSET ${skip} */ LIMIT 5`);\n" +
		"res.json(await sql`SELECT id FROM people WHERE EXISTS (SELECT 1 FROM logs LIMIT ${1}) LIMIT ${size}`);\n" +
		"res.json(await sql`SELECT id FROM people LIMIT ${size} % 10 OFFSET ${skip} % 10`);\n" +
		"res.json(await sql`SELECT id FROM people LIMIT 5 OFFSET ${skip}`);\n" +
		"});"
	project := testprogram.New(t, map[string]string{
		"node_modules/postgres/index.d.ts": `
			export interface Sql { (template: TemplateStringsArray, ...args: unknown[]): Promise<unknown[]> }
			export default function postgres(): Sql;
		`,
		"lists.ts": handler,
	})
	file := project.File(t, "lists.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
	var reports []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		reports = append(reports, report.RuleID)
	}
	expected := [][]string{nil, {"unbounded-list-query"}, nil, {"orm-deep-offset"}}
	checked := 0
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if !ast.IsTaggedTemplateExpression(node) {
			return
		}
		reports = nil
		Check(context, node)
		if !slices.Equal(reports, expected[checked]) {
			t.Errorf("%s reported %v, want %v", tsx.Text(file, node), reports, expected[checked])
		}
		checked++
	})
	if checked != len(expected) {
		t.Errorf("checked %d queries, want %d", checked, len(expected))
	}
}

func TestPostgresListIDScope(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/pg/index.d.ts": "export class Pool {query(text: string, args: any[]): any}",
		"lists.ts": `
			import { Pool } from "pg";
			const pool = new Pool();
			pool.query("SELECT * FROM people WHERE id = ANY($1)", [ids]);
			pool.query("SELECT * FROM people WHERE tenant = $1 AND p.id = ANY($2)", [tenant, selected, ...extra]);
			pool.query("SELECT * FROM people /* WHERE id = ANY($1) */ WHERE tenant = $1", [tenant]);
			pool.query("SELECT * FROM people WHERE EXISTS (SELECT 1 FROM logs WHERE id = ANY($1))", [others]);
			pool.query("SELECT * FROM people WHERE id = ANY($1) OR active", [ids]);
			pool.query("SELECT * FROM people WHERE id = ANY($2)", [...args, unknown]);
			pool.query("SELECT * FROM people WHERE NOT (id = ANY($1))", [ids]);
			pool.query("SELECT id FROM people WHERE id = ANY($1) UNION ALL SELECT id FROM staff", [people]);
			pool.query("SELECT id FROM people UNION SELECT id FROM staff WHERE id = ANY($1)", [staff]);
			pool.query("SELECT id FROM people WHERE id = ANY($1) AND EXISTS (SELECT id FROM staff UNION SELECT id FROM guests)", [outer]);
		`,
	})
	file := project.File(t, "lists.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
	var lists []string
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if !ast.IsCallExpression(node) {
			return
		}
		list := pgList(node, node.Expression(), context)
		if list == nil {
			t.Fatalf("missed list query %s", tsx.Text(file, node))
		}
		if list.IdList != nil {
			lists = append(lists, tsx.Text(file, list.IdList))
		}
	})
	if expected := []string{"ids", "selected", "outer"}; !slices.Equal(lists, expected) {
		t.Errorf("found ID bounds %v, want %v", lists, expected)
	}
}
