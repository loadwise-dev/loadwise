package requestsequelize

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestKnexImplicitExecution(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/knex/index.d.ts": `export interface Knex { (table: string): QueryBuilder }
export interface QueryBuilder extends PromiseLike<unknown[]> {
  where(flag: boolean): QueryBuilder;
  select(column: string): QueryBuilder;
}`,
		"main.ts": `import type { Knex } from "knex";
declare const db: Knex;
async function query() {
  const pending = db("wrapped").where(true);
  await ((pending!) as unknown);
  const unused = db("shadow");
  { const unused = Promise.resolve(); await unused; }
  let changed = db("reassigned");
  changed = db("replacement");
  await changed;
  const narrowed = db("narrowed").select("id");
  await narrowed;
  await (db("direct").where(true)).where(false);
  db("promise").then(() => {});
  return db("returned");
}
async function delayed() {
  const saved = db("captured");
  return async () => await saved;
}
function notAsync() { return db("not-run"); }
`,
	})
	file := project.File(t, "main.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
	var reported []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		reported = append(reported, testprogram.Text(file, report.Node))
	}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			CheckBuilderSelectStar(node, context)
		}
	})
	want := []string{
		`db("wrapped").where(true)`, `(db("direct").where(true)).where(false)`,
		`db("promise").then(() => {})`, `db("returned")`, `db("captured")`,
	}
	if !slices.Equal(reported, want) {
		t.Errorf("reported %v, want %v", reported, want)
	}
}
