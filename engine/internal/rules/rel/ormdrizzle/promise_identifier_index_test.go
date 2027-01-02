package ormdrizzle

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestwebhook"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestPromiseIdentifierFilters(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"batches.ts": `
			function single() { const jobs = [1]; return Promise.all(jobs); }
			function measured() { const jobs = [1]; void jobs.length; return Promise.all(jobs); }
			function escaped() { const jobs = [1]; const alias = { jobs }; return Promise.all(jobs); }
			function mutated() { const jobs = [1]; jobs.push(2); return Promise.all(jobs); }
		`,
	})
	file := project.File(t, "batches.ts")
	for _, statement := range tsx.Statements(file.AsNode()) {
		body := tsx.Statements(statement.Body())
		input := tsx.Arguments(body[len(body)-1].Expression())[0]
		name := statement.Name().Text()
		single := requestsql.SingleUseConstSource(input, project.Checker) != nil
		measured := requestwebhook.IsOnlyMeasured(input, project.Checker) != nil
		if single != (name == "single") || measured != (name == "single" || name == "measured") {
			t.Errorf("%s: single=%v, only measured=%v", name, single, measured)
		}
	}
}

func BenchmarkPromiseIdentifierIndex(benchmark *testing.B) {
	for _, count := range []int{1, 15, 60} {
		benchmark.Run(fmt.Sprintf("batches=%d", count), func(benchmark *testing.B) {
			var source strings.Builder
			source.WriteString("declare function send(id: string): Promise<void>;\n")
			for index := range count {
				fmt.Fprintf(&source, `async function batch%d(ids: string[]) {
					const jobs = ids.map(id => send(id));
					await Promise.all(jobs);
				}
				`, index)
			}
			project := testprogram.New(benchmark, map[string]string{"batches.ts": source.String()})
			file := project.File(benchmark, "batches.ts")
			var calls []*ast.Node
			for _, node := range tsx.Preorder(file) {
				if ast.IsCallExpression(node) {
					calls = append(calls, node)
				}
			}
			// Reuse compiled types but start each file pass with empty rule caches.
			defer project.Engine.Track()
			benchmark.ReportAllocs()
			for benchmark.Loop() {
				if reports := checkPromiseBatches(project, file, calls); reports != count {
					benchmark.Fatalf("reported %d batches, want %d", reports, count)
				}
			}
		})
	}
}

func checkPromiseBatches(project *testprogram.Project, file *ast.SourceFile, calls []*ast.Node) int {
	program := &rule.Program{
		Scan: &rule.Scan{CurrentDirectory: testprogram.Root, FS: project.FS},
		TS:   project.Program, Checker: project.Checker, Options: project.Engine.Options, FS: project.FS,
	}
	untrack := program.Track()
	defer untrack()
	context := rule.NewContext(program.Scan, program, file, "rel")
	reports := 0
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.RuleID == "unbounded-promise-all" {
			reports++
		}
	}
	for _, call := range calls {
		CheckUnboundedPromiseAll(call, context, nil)
	}
	return reports
}
