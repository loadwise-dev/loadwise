package ormdrizzle

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Top-level calls isolate creation matching from the later per-function
// lookup and lock checks. Reuse the syntax but resolve symbols afresh.
func BenchmarkCreatePrefilter(b *testing.B) {
	const header = `import { PrismaClient } from "@prisma/client";
const prisma = new PrismaClient();
declare const factory: { create(options?: object): unknown };
declare const payload: object, name: string;
`
	const unrelated = "Object.create(null); factory.create(); factory.create(payload); factory.create({name});\n"
	const prisma = "prisma.user.create({data: {name}});\n"
	const batches = 100
	for _, sample := range []struct{ name, calls string }{
		{"factory", unrelated},
		{"prisma", prisma},
		{"mixed", unrelated + prisma},
	} {
		b.Run(sample.name, func(b *testing.B) {
			project := testprogram.New(b, map[string]string{
				"package.json":         "{}",
				"prisma/schema.prisma": proofSchema,
				"service.ts":           header + strings.Repeat(sample.calls, batches),
			})
			file := project.File(b, "service.ts")
			var calls []*ast.Node
			for _, node := range tsx.Preorder(file) {
				if ast.IsCallExpression(node) {
					calls = append(calls, node)
				}
			}
			for _, mode := range []string{"proof", "full"} {
				b.Run(mode, func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						fork := project.Program.LoadwiseFork(project.Program.Host())
						typeChecker, release := fork.GetTypeChecker(b.Context())
						scan := &rule.Scan{CurrentDirectory: testprogram.Root, ProofOnlyRules: map[string]bool{findThenCreateRuleID: mode == "proof"}}
						program := &rule.Program{TS: fork, Checker: typeChecker, Options: fork.Options(), Scan: scan}
						program.FS = &programFS{project.FS, program}
						scan.FS = program.FS
						untrack := program.Track()
						context := rule.NewContext(scan, program, file, "rel")
						for _, call := range calls {
							Check(call, context)
						}
						untrack()
						release()
					}
				})
			}
		})
	}
}
