package ormprisma

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestPrismaCallSelectionKeepsIndependentChecks(t *testing.T) {
	const source = `
import { BookDelegate } from "@prisma/client";
import { CollectionBase } from "@prisma/orm-family-sql";
async function load(books: BookDelegate, collection: CollectionBase) {
  const first = (await books.findMany())[0];
  const chained = await collection.all().first();
  const exists = (await books.count()) > 0;
}`
	project := testprogram.New(t, map[string]string{
		"main.ts": source,
		"node_modules/@prisma/client/index.d.ts": `
export interface BookDelegate {
  findMany(): Promise<{ id: number }[]>;
  count(): Promise<number>;
}`,
		"node_modules/@prisma/orm-family-sql/index.d.ts": prisma8Collections,
	})
	project.Engine.FS = &prisma8FS{project.FS, project.Engine}
	scan := project.Engine.Scan
	scan.FS = project.Engine.FS
	file := project.File(t, "main.ts")
	for _, skipLoop := range []bool{true, false} {
		scan.SkipRules = map[string]bool{
			"prisma-query-in-loop":          skipLoop,
			"prisma-count-materialization":  true,
			"prisma-filter-materialization": true,
			"prisma-top-k-materialization":  true,
		}
		scan.ProofOnlyRules = map[string]bool{"prisma-query-in-loop": !skipLoop}
		context := rule.NewContext(scan, project.Engine, file, "performance")
		var reports []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			reports = append(reports, report.RuleID)
		}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				CheckPrismaCall(node, context)
			}
		})
		want := []string{"prisma-first-materialization", "prisma-first-materialization", "prisma-count-for-existence"}
		if !slices.Equal(reports, want) {
			t.Errorf("skipLoop=%v: got %v, want %v", skipLoop, reports, want)
		}
	}
}
