package ormprisma

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestReturnedRowCount(t *testing.T) {
	const client = `export interface UserDelegate { findMany(args?: object): Promise<object[]> }`
	const header = `import type {UserDelegate} from "@prisma/client";
		async function count(users: UserDelegate, where: object) {`
	for _, sample := range []struct {
		body string
		want bool
	}{
		{"return (await users.findMany({where})).length", true},
		{"const rows = await users.findMany({where}); return rows.length", true},
		{"const rows = await users.findMany(); return (rows.length)", true},
		{"const rows = await users.findMany(); return rows", false},
		{"const rows = await users.findMany(); return {rows, count: rows.length}", false},
		{"const rows = await users.findMany(); rows.pop(); return rows.length", false},
		{"const get = () => rows; const rows = await users.findMany(); return rows.length", false},
		{"const rows = await users.findMany({take: 5}); return rows.length", false},
		{"let rows = await users.findMany(); return rows.length", false},
		{"const rows = users.findMany(); return rows.length", false},
		{"const rows = await users.findMany(); return other.length", false},
	} {
		t.Run(sample.body, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"node_modules/@prisma/client/index.d.ts": client,
				"main.ts":                                header + sample.body + "}",
			})
			main := project.File(t, "main.ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, main, "perf")
			var count int
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				if report.RuleID == "prisma-count-materialization" {
					count++
				}
			}
			tsx.ForEachDescendant(main.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) {
					CheckPrismaCall(node, context)
				}
			})
			if count > 1 || (count == 1) != sample.want {
				t.Fatalf("got %d count findings, expected finding = %t", count, sample.want)
			}
		})
	}
}
