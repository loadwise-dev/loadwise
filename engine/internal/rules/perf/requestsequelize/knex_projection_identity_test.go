package requestsequelize

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestKnexDynamicProjectionKeepsWildcardSite(t *testing.T) {
	// No installed declarations. Resolve the client through its imported type.
	project := testprogram.New(t, map[string]string{"main.ts": `
		import type {Knex as Client} from "knex";
		declare const database: Client;
		const db = database;
		async function read(columns: string[], other: any) {
			await db("before").select("*").select(...columns);
			await db("after").select(columns).columns(...columns, "after.*");
			await db("both").select("*").select(...columns).select("both.*");
			await db("reset").select(...columns).clearSelect();
			await db("narrow").select("*").clearSelect().select(...columns);
			await db("unknown").select(...columns);
			await other("custom").select(...columns, "*");
		}`})
	file := project.File(t, "main.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
	var sites []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		site := report.Node
		if report.RuleID != selectStarRuleID {
			t.Fatalf("unexpected rule %s", report.RuleID)
		}
		if ast.IsIdentifier(site) {
			sites = append(sites, site.Text()+" in "+testprogram.Text(file, site.Parent.Parent))
			return
		}
		sites = append(sites, testprogram.Text(file, site))
	}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			CheckBuilderSelectStar(node, context)
		}
	})
	want := []string{
		`select in db("before").select("*")`,
		`columns in db("after").select(columns).columns(...columns, "after.*")`,
		`select in db("both").select("*").select(...columns).select("both.*")`,
		`db("reset").select(...columns).clearSelect()`,
	}
	if !slices.Equal(sites, want) {
		t.Fatalf("reported %v, want %v", sites, want)
	}
}
