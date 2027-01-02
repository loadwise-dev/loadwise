package requestsequelize

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Exercise the full hook with fresh rule caches, including non-Knex await
// sites in a program that also imports the driver.
func BenchmarkKnexClientChecks(b *testing.B) {
	for _, sample := range []struct {
		name, body string
		want       int
	}{
		{"service", "await store.fetch(1);", 0},
		{"unresolved", "await missing.fetch(1);", 0},
		{"narrow", "await db('users').select('id').where(true);", 0},
		{"implicit", "await db('users').where(true);", 1},
		{"explicit", "await db('users').select('*').where(true);", 1},
	} {
		for _, size := range []int{16, 512} {
			b.Run(fmt.Sprintf("%s/%d", sample.name, size), func(b *testing.B) {
				project := testprogram.New(b, map[string]string{
					"node_modules/knex/index.d.ts": `export interface Knex { (table: string): QueryBuilder }
						export interface QueryBuilder { select(column: string): QueryBuilder; where(flag: boolean): QueryBuilder }`,
					"main.ts": `import type {Knex} from "knex";
						declare const db: Knex, missing: any;
						declare const store: {fetch(id: number): Promise<number>};
						async function run() {` + strings.Repeat(sample.body+"\n", size) + "}",
				})
				file := project.File(b, "main.ts")
				var calls []*ast.Node
				tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
					if ast.IsCallExpression(node) {
						calls = append(calls, node)
					}
				})
				b.ReportAllocs()
				for b.Loop() {
					program := &rule.Program{TS: project.Program, Checker: project.Checker, FS: project.FS,
						Options: project.Engine.Options, Scan: project.Engine.Scan}
					untrack := program.Track()
					context := rule.NewContext(program.Scan, program, file, "perf")
					reports := 0
					context.Reporter = func(*rule.Context, rule.Report) { reports++ }
					for _, call := range calls {
						CheckBuilderSelectStar(call, context)
					}
					untrack()
					if reports != size*sample.want {
						b.Fatalf("got %d reports, want %d", reports, size*sample.want)
					}
				}
			})
		}
	}
}
