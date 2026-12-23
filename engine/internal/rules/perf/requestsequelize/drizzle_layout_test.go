package requestsequelize

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func drizzleReports(t *testing.T, files map[string]string) []string {
	t.Helper()
	project := testprogram.New(t, files)
	main := project.File(t, "main.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, main, "perf")
	var reports []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		reports = append(reports, report.RuleID+" "+testprogram.Text(main, report.Node))
	}
	tsx.ForEachDescendant(main.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			CheckDrizzleCall(node, context)
		}
	})
	return reports
}

func TestDrizzleLayouts(t *testing.T) {
	const client = `interface Query extends Promise<unknown[]> {
		from(table: unknown): Query;
		where(condition: unknown): Query;
		set(data: object): Query;
	}
	export interface OWNER { select(): Query; update(table: unknown): Query; }`
	const source = `import type {OWNER} from "MODULE";
		async function load(db: OWNER, ids: number[], users: object) {
			for (const id of ids) await db.select().from(users).where(id);
			await db.update(users).set({enabled: true});
			await db.update(users).set({enabled: true}).where(ids[0]);
		}`
	for _, sample := range []struct {
		module, owner string
		database      bool
	}{
		{"drizzle-orm/pg-core/db", "PgDatabase", true},
		{"drizzle-orm/pg-core/async/db", "BasePgAsyncDatabase", true},
		{"drizzle-orm/singlestore-core/db", "SingleStoreDatabase", true},
		{"drizzle-orm/mysql-core/index", "MySqlTransaction", true},
		{"drizzle-orm/pg-core/async/db", "QueryBuilder", false},
		{"drizzle-orm/pg-core/effect/db", "PgEffectDatabase", false},
		{"drizzle-orm/pg-core/node_modules/cache/db", "PgDatabase", false},
		{"drizzle-orm/driver/db", "PgDatabase", false},
		{"cache/pg-core/async/db", "PgDatabase", false},
	} {
		t.Run(sample.module+"/"+sample.owner, func(t *testing.T) {
			replace := strings.NewReplacer("MODULE", sample.module, "OWNER", sample.owner)
			got := drizzleReports(t, map[string]string{
				"main.ts": replace.Replace(source),
				"node_modules/" + sample.module + ".d.ts": replace.Replace(client),
			})
			var want []string
			if sample.database {
				want = []string{"drizzle-query-in-loop select", "drizzle-unfiltered-write update"}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("reports = %v, want %v", got, want)
			}
		})
	}
}
