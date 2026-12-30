package requestsequelize

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const kyselyTestClient = `export interface Kysely { selectFrom(source: unknown): SelectQueryBuilder }
	export interface SelectQueryBuilder {
		selectAll(): SelectQueryBuilder;
		select(column: string): SelectQueryBuilder;
		clearSelect(): SelectQueryBuilder;
		where(condition: boolean): SelectQueryBuilder;
		as(name: string): unknown;
		execute(): Promise<unknown[]>;
		executeTakeFirst(): Promise<unknown>;
		executeTakeFirstOrThrow(): Promise<unknown>;
		compile(): unknown;
	}`

func TestKyselyIdentifierVariants(t *testing.T) {
	testprogram.IdentifierVariants(t, "client", `
import type { Kysely } from "kysely";
declare const db: Kysely;
const client = db;
function query() { {{ref}}.selectFrom("actual").selectAll().execute(); }
function local(client: any) { {{ref}}.selectFrom("shadow").selectAll().execute(); }
`, func(t *testing.T, source string) {
		got := kyselySelectAllReports(t, source)
		if len(got) != 1 || !strings.Contains(got[0], `selectFrom("actual")`) {
			t.Errorf("reported %v, want only the aliased Kysely client", got)
		}
	})
}

func TestKyselyDerivedTablesAndExecutedQueries(t *testing.T) {
	const source = `import type { Kysely } from "kysely";
	declare const db: Kysely, filter: boolean;
	declare function consume(rows: Promise<unknown[]>): void;
	const ranked = db.selectFrom("ranked").select("score");
	const limited = filter ? db.selectFrom(ranked.as("limited")).selectAll().where(filter) : ranked;
	db.selectFrom(limited.as("input")).select("score").execute();
	const both = filter ? ranked : db.selectFrom("both").selectAll();
	db.selectFrom(both.as("inner")).select("score").execute();
	both.execute();
	consume(db.selectFrom("direct").selectAll().execute());
	db.selectFrom("unawaited").selectAll().execute();
	const pending = db.selectFrom("stored").selectAll().execute();
	consume(pending);
	const first = db.selectFrom("first").selectAll();
	first.compile();
	first.executeTakeFirst();
	const required = db.selectFrom("required").selectAll();
	required.executeTakeFirstOrThrow();
	required.compile();
	const preview = db.selectFrom("preview").selectAll();
	preview.compile();
	db.selectFrom("cleared").selectAll().clearSelect().select("id").execute();
	db.selectFrom("unused").selectAll();`
	calls := kyselySelectAllReports(t, source)
	want := []string{
		`db.selectFrom("both").selectAll()`,
		`db.selectFrom("direct").selectAll()`,
		`db.selectFrom("unawaited").selectAll()`,
		`db.selectFrom("stored").selectAll()`,
		`db.selectFrom("first").selectAll()`,
		`db.selectFrom("required").selectAll()`,
	}
	if !slices.Equal(calls, want) {
		t.Errorf("reported %v, want %v", calls, want)
	}
}

func kyselySelectAllReports(t *testing.T, source string) []string {
	t.Helper()
	project := testprogram.New(t, map[string]string{"main.ts": source, "node_modules/kysely/index.d.ts": kyselyTestClient})
	main := project.File(t, "main.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, main, "perf")
	var calls []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		calls = append(calls, testprogram.Text(main, report.Node.Parent.Parent))
	}
	tsx.ForEachDescendant(main.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			checkKyselySelectAll(node, context)
		}
	})
	return calls
}

func BenchmarkBuilderChain(b *testing.B) {
	isClient := func(node *ast.Node) bool { return ast.IsIdentifier(node) && node.Text() == "db" }
	for _, count := range []int{4, 64, 256} {
		b.Run(fmt.Sprintf("filters=%d", count), func(b *testing.B) {
			top := parseExpression("db.selectFrom('rows')" + strings.Repeat(".where(active)", count) + ".selectAll()")
			b.ReportAllocs()
			for b.Loop() {
				chain := builderChainOf(top, isClient, nil, nil)
				if chain == nil || len(chain.steps) != count+2 || chain.steps[0].name != "selectFrom" || chain.steps[count+1].name != "selectAll" {
					b.Fatal("lost ordered query steps")
				}
			}
		})
	}
}
