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

// Keep the TypeScript checker warm but start every batch with fresh rule state.
// Call only existing entry points so this benchmark can run against the baseline.
func BenchmarkPromiseRecovery(b *testing.B) {
	const count = 100
	var source strings.Builder
	source.WriteString("declare function load(): Promise<number>; declare function log(): void;\n")
	for index := range count {
		fmt.Fprintf(&source, `
async function job%[1]d() {
  try { return await load() } catch { log(); log(); log(); return 0 }
}

const handler%[1]d = () => { log(); log(); log(); return 0 };
load().catch(handler%[1]d);
`, index)
	}
	project := testprogram.New(b, map[string]string{"jobs.ts": source.String()})
	file := project.File(b, "jobs.ts")
	var guards, chains []*ast.Node
	for _, node := range tsx.Statements(file.AsNode()) {
		if ast.IsFunctionDeclaration(node) && node.Body() != nil {
			guards = append(guards, node)
		}
		if ast.IsExpressionStatement(node) {
			chains = append(chains, node.Expression())
		}
	}
	for _, distinct := range []int{1, count} {
		b.Run(fmt.Sprintf("distinct=%d", distinct), func(b *testing.B) {
			batch := func() {
				program := &rule.Program{TS: project.Program, Checker: project.Checker, Options: project.Program.Options(), FS: project.FS, Scan: project.Engine.Scan}
				context := rule.NewContext(program.Scan, program, file, "rel")
				for index := range count {
					slot := index % distinct
					if !containedByTryCatch(guards[slot], context) || !rejectionHandled(chains[slot], context) {
						b.Fatal("unexpected escaping failure")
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

func BenchmarkPromiseCallbackProof(b *testing.B) {
	project := testprogram.New(b, map[string]string{
		"service.ts": ioServices,
		"use.ts": `import { Service } from "./service";
declare const service: Service;
setInterval(async () => { await service.enqueue() }, 1000);`,
	})
	file := project.File(b, "use.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	context.Scan.ProofOnlyRules = map[string]bool{callbackRule: true}
	call := tsx.Statements(file.AsNode())[2].Expression()
	reports := 0
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.Details == nil || report.Details.String("confidence") != "confirmed" {
			b.Fatal("expected a confirmed callback rejection")
		}
		reports++
	}
	Check(call, context)
	b.ReportAllocs()
	for b.Loop() {
		reports = 0
		Check(call, context)
		if reports != 1 {
			b.Fatal("expected one callback report")
		}
	}
}
