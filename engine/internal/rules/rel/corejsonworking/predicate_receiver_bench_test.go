package corejsonworking

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func BenchmarkArrayPredicateReceiver(b *testing.B) {
	const header = `declare const rows: number[], tuple: [number, number], custom: { filter(fn: (value:number)=>Promise<boolean>): number[] }, borrowed:{ filter:Array<number>["filter"] };
 const keep = async (value:number)=>value>0;
 `
	const native = "rows.filter(keep); tuple.some(keep);\n"
	const custom = "borrowed.filter(keep); custom.filter(keep);\n"
	const batches = 80
	for _, sample := range []struct {
		name, source string
		expected     int
	}{
		{"custom", custom, 0},
		{"native", native, 2},
		{"mixed", native + custom, 2},
	} {
		b.Run(sample.name, func(b *testing.B) {
			project := testprogram.New(b, map[string]string{"samples.ts": header + strings.Repeat(sample.source, batches)})
			var calls []*ast.Node
			for _, node := range tsx.Preorder(project.File(b, "samples.ts")) {
				if ast.IsCallExpression(node) {
					calls = append(calls, node)
				}
			}
			countMatches := func(typeChecker *checker.Checker) int {
				count := 0
				for _, call := range calls {
					if nativeArrayPredicateMember(call, typeChecker) != nil {
						count++
					}
				}
				return count
			}
			want := batches * sample.expected
			b.Run("fresh", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					fork := project.Program.LoadwiseFork(project.Program.Host())
					typeChecker, release := fork.GetTypeChecker(b.Context())
					tracked := &rule.Program{TS: fork, Checker: typeChecker, Options: fork.Options(), Scan: project.Engine.Scan, FS: project.FS}
					untrack := tracked.Track()
					got := countMatches(typeChecker)
					untrack()
					release()
					if got != want {
						b.Fatalf("got %d, want %d", got, want)
					}
				}
			})
			b.Run("warm", func(b *testing.B) {
				countMatches(project.Checker)
				b.ReportAllocs()
				for b.Loop() {
					if got := countMatches(project.Checker); got != want {
						b.Fatalf("got %d, want %d", got, want)
					}
				}
			})
		})
	}
}
