package collectionsdatastores

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestPostgresStaticMembersAndDirections(t *testing.T) {
	const source = `
      import { Pool } from "pg"
      declare const pool: Pool
      declare const dynamic: string
      declare const replica: {connect(): Promise<{query(sql:string):void}>}
      async function test() {
        const count = (await pool.query("SELECT id FROM sale")).rows.length;
        const count2 = (await pool["query"]("SELECT id FROM sale"))["rows"]["length"];
        const first = (await pool.query("SELECT id FROM sale"))["rows"][0];
        const filtered = (await pool.query("SELECT id FROM sale"))["rows"].filter(row => row.id === 4);
        const cheapest = (await pool.query("SELECT id FROM sale")).rows.sort((a,b) => a.id-b.id).slice(0,3);
        const largest = (await pool.query("SELECT id FROM sale")).rows.sort((a,b) => b.id-a.id).slice(0,3);
        const bracketed = (await pool["query"]("SELECT id FROM sale"))['rows'].sort((a,b) => b.id-a.id).slice(0,3);
        const unknown = (await pool.query("SELECT id FROM sale"))[dynamic].length;
        const noLength = (await pool.query("SELECT id FROM sale")).rows[dynamic];
        const small = (await pool.query("SELECT id FROM sale LIMIT 10"))["rows"]["length"];
        (await pool.connect()).query("select 1");
        (await pool["connect"]())["query"]("select 1");
        (await pool.connect())[dynamic]("select 1");
        (await pool[dynamic]()).query("select 1");
        (await pool["connect"]()).query?.("select 1");
        (await pool.connect?.()).query("select 1");
        (await replica["connect"]())["query"]("select 1");
        const conn = await pool.connect();
        conn.query("select 1");
        conn.release();
      }
    `
	project := testprogram.New(t, map[string]string{
		"queries.ts": source,
		"node_modules/pg/index.d.ts": `
          export class PoolClient {
            query(sql:string): Promise<{rows:{id:number}[]}>;
            release(): void;
          }
          export class Pool {
            query(sql:string): Promise<{rows:{id:number}[]}>;
            connect(): Promise<PoolClient>;
          }
        `,
	})
	project.Engine.Scan.Policy = &rule.Policy{}
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "queries.ts"), "performance")
	var reports []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		description := report.RuleID
		if report.RuleID == "pg-top-k-materialization" {
			if strings.Contains(report.Message, " ASC,") {
				description += ":ASC"
			} else if strings.Contains(report.Message, " DESC,") {
				description += ":DESC"
			}
		}
		reports = append(reports, description)
	}
	tsx.ForEachDescendant(context.File.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			CheckPostgresCall(node, context)
			CheckPoolCreation(node, context)
		}
	})
	want := []string{
		"pg-count-materialization", "pg-count-materialization", "pg-first-materialization", "pg-filter-materialization",
		"pg-top-k-materialization:ASC", "pg-top-k-materialization:DESC", "pg-top-k-materialization:DESC",
		"pg-unreleased-checkout", "pg-unreleased-checkout",
	}
	if !slices.Equal(reports, want) {
		t.Errorf("got %v, want %v", reports, want)
	}
}
