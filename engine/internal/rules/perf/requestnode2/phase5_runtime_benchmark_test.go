package requestnode2

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func BenchmarkPhase5Runtime(b *testing.B) {
	const unrelated = "rows.includes(1); consume(1);"
	const batch = "await Promise.all(req.body.ids.map(id => send(id)));"
	const stringify = "for (const row of rows) consume(JSON.stringify(choices));"
	for _, sample := range []struct {
		name, operations string
		proofOnly        bool
	}{
		{"sparse", strings.Repeat(unrelated, 16), false},
		{"promise", batch, false},
		{"stringify", stringify, false},
		{"outsideLoop", "consume(JSON.stringify(choices));", false},
		{"combined", batch + stringify + strings.Repeat(unrelated, 16), false},
		{"proofPromise", batch, true},
		{"proofCombined", batch + stringify + strings.Repeat(unrelated, 16), true},
	} {
		b.Run(sample.name, func(b *testing.B) {
			const count = 16
			files := make(map[string]string, count)
			for index := range count {
				files[fmt.Sprintf("src/worker%d.ts", index)] = `
declare const req: { body: { ids: number[] } };
declare function send(value: number): Promise<void>;
declare function consume(value: unknown): void;
const choices = [1,2,3,4,5,6,7,8,9];
export async function run(rows: number[]) {` + sample.operations + "}"
			}
			project := testprogram.New(b, files)
			program := project.Engine
			if sample.proofOnly {
				program.Scan.ProofOnlyRules = map[string]bool{"unbounded-promise-all": true}
			}
			program.FS = &stringifyFS{FS: project.FS, program: program}
			program.Scan.FS = program.FS
			var calls [count][]*ast.Node
			var sources [count]*ast.SourceFile
			for index := range count {
				sources[index] = project.File(b, fmt.Sprintf("src/worker%d.ts", index))
				for _, node := range tsx.Preorder(sources[index]) {
					if ast.IsCallExpression(node) {
						calls[index] = append(calls[index], node)
					}
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				// Keep parsed syntax and the tracked program identity, but start
				// each pass with fresh rule caches, as a new program would.
				*program = rule.Program{TS: program.TS, Checker: program.Checker, Options: program.Options, FS: program.FS, Scan: program.Scan}
				for index, source := range sources {
					context := rule.NewContext(program.Scan, program, source, "performance")
					context.Reporter = func(*rule.Context, rule.Report) {}
					for _, call := range calls[index] {
						CheckPhase5PerfNode(context, call)
					}
				}
			}
		})
	}
}
