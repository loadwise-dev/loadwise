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

func BenchmarkFloatingPromiseResolution(b *testing.B) {
	const handlers, groups = 100, 10
	var source strings.Builder
	source.WriteString(`import { record as track, submit } from "./actions";
		const metrics = { increment() {} };
		function update() {}
	`)
	for index := range handlers {
		fmt.Fprintf(&source, "export async function handle%d() {\n", index)
		source.WriteString(strings.Repeat("track(); metrics.increment(); update(); track(); submit();\n", groups))
		source.WriteString("}\n")
	}
	project := testprogram.New(b, map[string]string{
		"actions.ts": `export function record() {}
			export async function submit() { throw Error() }`,
		"handlers.ts": source.String(),
	})
	file := project.File(b, "handlers.ts")
	var calls []*ast.Node
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			calls = append(calls, node)
		}
	}
	for _, proofOnly := range []bool{false, true} {
		b.Run(fmt.Sprintf("proofOnly=%t", proofOnly), func(b *testing.B) {
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
			context.Scan.ProofOnlyRules = map[string]bool{floatingPromiseRule: proofOnly}
			confirmed := 0
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				if report.Details == nil || report.Details.String("confidence") != "confirmed" {
					b.Fatal("unexpected unconfirmed report")
				}
				confirmed++
			}
			check := func() {
				confirmed = 0
				for _, call := range calls {
					FloatingPromisesCheck(call, context)
				}
				if confirmed != handlers*groups {
					b.Fatalf("got %d confirmed reports, want %d", confirmed, handlers*groups)
				}
			}
			check() // Warm the checker before timing the rule.
			b.ReportAllocs()
			for b.Loop() {
				check()
			}
		})
	}
}
