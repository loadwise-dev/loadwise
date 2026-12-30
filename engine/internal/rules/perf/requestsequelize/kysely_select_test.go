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

func TestKyselyDerivedTablesAndExecutedQueries(t *testing.T) {
	const client = `export interface Kysely { selectFrom(source: unknown): SelectQueryBuilder }
	export interface SelectQueryBuilder {
		selectAll(): SelectQueryBuilder;
		select(column: string): SelectQueryBuilder;
		clearSelect(): SelectQueryBuilder;
		where(condition: boolean): SelectQueryBuilder;
		as(name: string): unknown;
		execute(): Promise<unknown[]>;
	}`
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
	db.selectFrom("cleared").selectAll().clearSelect().select("id").execute();
	db.selectFrom("unused").selectAll();`
	project := testprogram.New(t, map[string]string{"main.ts": source, "node_modules/kysely/index.d.ts": client})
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
	want := []string{
		`db.selectFrom("both").selectAll()`,
		`db.selectFrom("direct").selectAll()`,
		`db.selectFrom("unawaited").selectAll()`,
		`db.selectFrom("stored").selectAll()`,
	}
	if !slices.Equal(calls, want) {
		t.Errorf("reported %v, want %v", calls, want)
	}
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
