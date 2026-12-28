package requestnode2

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestDrizzleTransactionRace(t *testing.T) {
	const declarations = `
		interface Query extends Promise<{views: number}[]> {
			from(table: object): this;
			where(condition: unknown): this;
			for(mode: string): this;
			set(update: object): this;
		}
		export interface PgDatabase {
			transaction(work: (tx: PgDatabase) => Promise<void>, options?: object): Promise<void>;
			select(): Query;
			update(table: object): Query;
		}`
	const source = `import type {PgDatabase} from "drizzle-orm/pg-core/db";
		async function increment(db: PgDatabase, posts: object, id: number) {
			await db.transaction(async tx => {
				const [row] = await tx.select().from(posts).where(id);
				await tx.update(posts).set({views: row.views + 1}).where(id);
			});
		}`
	for _, sample := range []struct {
		name, old, replacement string
		want                   bool
	}{
		{"no explicit isolation", "", "", true},
		{"locked", ".from(posts)", ".from(posts).for('update')", false},
		{"serializable", "});", "}, {isolationLevel: 'serializable'});", false},
		{"repeatable read", "});", "}, {isolationLevel: 'repeatable read'});", false},
		{"unknown options", "});", "}, options);", false},
		{"other dialect", "pg-core", "sqlite-core", false},
		{"atomic", "row.views + 1", "incrementInSql(posts)", false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"main.ts": strings.Replace(source, sample.old, sample.replacement, 1),
				"node_modules/drizzle-orm/pg-core/db.d.ts":     declarations,
				"node_modules/drizzle-orm/sqlite-core/db.d.ts": declarations,
			})
			main := project.File(t, "main.ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, main, "perf")
			var reports []rule.Report
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				reports = append(reports, report)
			}
			tsx.ForEachDescendant(main.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) {
					checkCheckThenUpdateRace(node, context)
				}
			})
			if !sample.want && len(reports) != 0 || sample.want && (len(reports) != 1 ||
				reports[0].ContextualReason == "" || strings.Contains(reports[0].Message, "outside a transaction")) {
				t.Fatalf("unexpected reports: %+v", reports)
			}
		})
	}
}
