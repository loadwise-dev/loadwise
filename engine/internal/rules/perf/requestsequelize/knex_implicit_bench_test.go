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

// Reuse the parsed TypeScript and checker but start each pass with fresh Loadwise caches,
// so the benchmark includes the work to index a file and resolve its variable references.
func BenchmarkImplicitStarInitializers(b *testing.B) {
	for _, size := range []int{16, 512} {
		for _, every := range []int{0, 16, 1} {
			b.Run(fmt.Sprintf("calls=%d/awaitEvery=%d", size, every), func(b *testing.B) {
				var source strings.Builder
				source.WriteString("declare function load(index: number): Promise<number>;\nasync function run() {\n")
				for i := range size {
					fmt.Fprintf(&source, "const result%d = load(%d);\n", i, i)
					if every > 0 && i%every == 0 {
						fmt.Fprintf(&source, "await result%d;\n", i)
					}
				}
				source.WriteString("}\n")
				project := testprogram.New(b, map[string]string{"main.ts": source.String()})
				file := project.File(b, "main.ts")
				var calls []*ast.Node
				tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
					if ast.IsCallExpression(node) {
						calls = append(calls, node)
					}
				})
				if len(calls) != size {
					b.Fatalf("parsed %d calls, want %d", len(calls), size)
				}
				b.ReportAllocs()
				for b.Loop() {
					program := &rule.Program{TS: project.Program, Checker: project.Checker, FS: project.FS,
						Options: project.Engine.Options, Scan: project.Engine.Scan}
					untrack := program.Track()
					context := rule.NewContext(program.Scan, program, file, "perf")
					for _, call := range calls {
						CheckBuilderSelectStar(call, context)
					}
					untrack()
				}
			})
		}
	}
}
