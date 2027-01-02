package queryloopsguard

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Keep checker setup out of the timing but rebuild the per-body summary each time.
func BenchmarkServiceBodySummary(benchmark *testing.B) {
	const localCalls = 64
	project := testprogram.New(benchmark, map[string]string{
		"node_modules/@prisma/client/index.d.ts": `export declare class PrismaClient { user: {findUnique(opts:object):Promise<object>} }`,
		"service.ts": `import {PrismaClient} from '@prisma/client';
 class Consumer {
   constructor(private readonly db: PrismaClient) {}
   normalize(value: number) { return value; }
   async run(id: number) {
 ` + strings.Repeat("this.normalize(id);\n", localCalls) + `
     return this.db.user.findUnique({where:{id}});
   }
 }`,
	})
	method := testprogram.Find(project.File(benchmark, "service.ts"), func(node *ast.Node) bool { return ast.IsMethodDeclaration(node) && node.Name().Text() == "run" })
	compute := func() *bodySummary {
		return summarize(method, project.Checker, project.FS, make(map[*ast.Node]*bodySummary))
	}
	if result := compute(); len(result.operations) != 1 || len(result.callees) != localCalls {
		benchmark.Fatal("expected local calls and one database query")
	}
	benchmark.ReportAllocs()
	for benchmark.Loop() {
		compute()
	}
}
