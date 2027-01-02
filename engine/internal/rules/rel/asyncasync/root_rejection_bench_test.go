package asyncasync

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Keep the declaration count and call sites fixed. Only the number of
// different helpers invoked by those sites varies between workloads.
func BenchmarkRootRejection(b *testing.B) {
	const count = 100
	for _, distinct := range []int{1, count} {
		b.Run(fmt.Sprintf("distinct=%d", distinct), func(b *testing.B) {
			var source strings.Builder
			for index := range count {
				fmt.Fprintf(&source, "async function job%d() { const response = await fetch('/data'); return response.json() }\n", index)
			}
			for index := range count {
				fmt.Fprintf(&source, "job%d();\n", index%distinct)
			}
			project := testprogram.New(b, map[string]string{"jobs.ts": source.String()})
			file := project.File(b, "jobs.ts")
			var calls []*ast.Node
			for _, statement := range tsx.Statements(file.AsNode()) {
				if ast.IsExpressionStatement(statement) {
					calls = append(calls, statement.Expression())
				}
			}
			if len(calls) != count {
				b.Fatalf("got %d calls", len(calls))
			}
			batch := func() {
				program := &rule.Program{TS: project.Program, Checker: project.Checker, Options: project.Program.Options(), FS: project.FS, Scan: project.Engine.Scan}
				context := rule.NewContext(program.Scan, program, file, "rel")
				for _, call := range calls {
					symbol := calleeSymbol(call, context)
					if !discardedRejectionForSymbol(call, inspectableHelperForSymbol(call, symbol), symbol, context) {
						b.Fatal("lost rejection")
					}
				}
			}
			batch()
			b.ReportAllocs()
			for b.Loop() {
				batch()
			}
		})
	}
}
