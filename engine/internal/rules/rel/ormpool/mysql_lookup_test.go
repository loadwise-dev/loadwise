package ormpool

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestPoolLookupOptions(t *testing.T) {
	const filename = "orders.ts"
	project := testprogram.New(t, map[string]string{
		"node_modules/mysql2/index.d.ts": `
export interface Pool {
  query(args: string, callback: () => void): void;
  query(args: string | { sql: string }): Promise<unknown>;
  execute(args: string | { sql: string }): Promise<unknown>;
}
`,
		filename: `import type { Pool } from "mysql2";
declare const pool: Pool, options: object, suffix: string;
async function insert() {
  const sql = "SELECT LAST_INSERT_ID() AS id";
  const lookup = { sql };
  await pool.query("INSERT INTO a VALUES (1)");
  await pool.query({ sql: "SELECT LAST_INSERT_ID()" });
  await pool.execute({ sql: "INSERT INTO a VALUES (2)" });
  await pool.execute({ sql: sql });
  await pool.query("INSERT INTO a VALUES (3)");
  await pool.query(lookup);
  await pool.query("INSERT INTO a VALUES (4)");
  await pool.query({ sql: sql, ...options });
  await pool.query("INSERT INTO a VALUES (5)");
  await pool.query(` + "`SELECT LAST_INSERT_ID()${suffix}`" + `);
  lookup.sql = "SELECT 1";
  await pool.query("INSERT INTO a VALUES (6)");
  await pool.query(lookup);
  await pool.query("SELECT LAST_INSERT_ID()");
  await pool.query("INSERT INTO a VALUES (7)");
  await pool.query("SELECT LAST_INSERT_ID()");
  await pool.query("INSERT INTO a VALUES (8)");
  await pool.execute({ sql: "SELECT 1", ...{ sql } });
}
function afterInsert() { pool.query({ sql: "SELECT LAST_INSERT_ID()" }); }
pool.query("INSERT INTO a VALUES (9)", afterInsert);
function reused() { pool.query({ sql: "SELECT LAST_INSERT_ID()" }); }
pool.query("INSERT INTO a VALUES (10)", reused);
pool.query("SELECT 1", reused);
`,
	})
	file := project.File(t, filename)
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var lines []int
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		lines = append(lines, tsx.ECMALine(file, tsx.Start(file, report.Node))+1)
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			Check(node, context)
		}
	}
	if want := []int{7, 9, 11, 21, 23, 25}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}
