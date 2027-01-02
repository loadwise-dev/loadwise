package queryloopsguard

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestServiceReadsInNativeAndCustomCallbacks(t *testing.T) {
	const source = `
import type { Model } from "mongoose";
interface Deferred { map(fn: (id: number) => Promise<unknown>): void }
class Store {
  constructor(private rows: Model<Record>) {}
  async read(id: number) { return await this.rows.findOne({id}).exec() }
  async run(ids: readonly number[], deferred: Deferred) {
    deferred.map(id => this.read(id))
    await Promise.all(ids.map(id => this["read"](id)))
  }
}`
	project := testprogram.New(t, map[string]string{"store.ts": source})
	file := project.File(t, "store.ts")
	context := &model.PerformanceRuleContext{Context: rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")}
	var reports []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		reports = append(reports, testprogram.Text(file, report.Node))
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			ServiceLoopsCheck(node, context)
		}
	}
	if len(reports) != 1 || reports[0] != `"read"` {
		t.Fatalf("expected only the indexed call inside the array mapper, got %q", reports)
	}
}

// Reuse the bound source but give each pass a fresh checker and rule caches.
// Resolving map normally infers the entire result object for each callback.
func BenchmarkServiceLoopCallbacks(b *testing.B) {
	const header = `
declare const rows: readonly {id: number, name: string}[];
declare function format(id: number): string;
declare const deferred: {map(fn: (id: number) => string): void};
`
	const callbacks = `
rows.map(row => ({id: row.id, name: row.name, label: format(row.id)}))
rows.forEach(row => format(row.id))
deferred.map(id => format(id))
`
	project := testprogram.New(b, map[string]string{"service.ts": header + strings.Repeat(callbacks, 128)})
	file := project.File(b, "service.ts")
	var calls []*ast.Node
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			calls = append(calls, node)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		fresh, _ := checker.NewChecker(project.Program, nil)
		program := &rule.Program{TS: project.Program, Checker: fresh, Options: project.Engine.Options, FS: project.FS, Scan: project.Engine.Scan}
		untrack := program.Track()
		context := &model.PerformanceRuleContext{Context: rule.NewContext(program.Scan, program, file, "performance")}
		for _, call := range calls {
			ServiceLoopsCheck(call, context)
		}
		untrack()
	}
}
