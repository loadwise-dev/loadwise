package requestsequelize

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestBuilderClientImportFallback(t *testing.T) {
	for _, sample := range []struct {
		module, typeName string
		check            func(*ast.Node, *rule.Context) bool
	}{
		{"knex", "Knex", isKnexClient},
		{"kysely", "Kysely", isKyselyClient},
	} {
		t.Run(sample.module, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{"main.ts": `
				import type { ` + sample.typeName + ` as Client } from "` + sample.module + `";
				declare const database: Client;
				const alias = database;
				declare const unrelated: any;
				use(alias, alias as object, unrelated, unrelated as object);
			`})
			file := project.File(t, "main.ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
			call := testprogram.Find(file, ast.IsCallExpression)
			for i, argument := range tsx.Arguments(call) {
				if sample.check(argument, context) != (i < 2) {
					t.Errorf("unexpected client recognition for %s", testprogram.Text(file, argument))
				}
			}
		})
	}
}

func TestKnexProjectionCandidates(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/knex/index.d.ts": `export interface Knex { (table: string): QueryBuilder }
			export interface QueryBuilder {
				select(...columns: unknown[]): QueryBuilder;
				clearSelect(): QueryBuilder;
			}`,
		"main.ts": `import type {Knex, QueryBuilder} from "knex";
			declare const db: Knex, pending: QueryBuilder;
			async function run() {
				await db("users").select("id");
				await db("users").select(["id", "users.*"]);
				await db("users").select("id").clearSelect();
				await db("users").select();
				await pending.select("*");
				await pending.clearSelect();
			}`,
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
	want := []string{"select", `db("users").select("id").clearSelect()`, `db("users").select()`, "select"}
	if !slices.Equal(reported, want) {
		t.Errorf("reported %v, want %v", reported, want)
	}
}
