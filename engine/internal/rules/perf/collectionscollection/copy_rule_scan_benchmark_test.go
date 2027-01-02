package collectionscollection

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Time a full loop-copy rule pass over one typed file, including the report
// decision. Program construction, other rules and CLI formatting are excluded.
// The baseline reports the terminal case. Keep reports/op in the comparison.
func BenchmarkCopyRuleScan(b *testing.B) {
	for _, sample := range []struct{ name, tail string }{
		{"ordinary-call", "consume(row);"},
		{"direct-break", "break;"},
		{"conditional-break", "if (stop) break;"},
		{"mixed-continue", "if (stop) break; else continue;"},
		{"terminal", "if (stop) { break } else { return result }"},
	} {
		b.Run(sample.name, func(b *testing.B) {
			scan := newCopyRuleScan(b, sample.tail)
			b.ReportAllocs()
			reports := 0
			for b.Loop() {
				reports += scan()
			}
			b.ReportMetric(float64(reports)/float64(b.N), "reports/op")
		})
	}
}

func newCopyRuleScan(t testing.TB, tail string) func() int {
	project := testprogram.New(t, map[string]string{
		"batch.ts": `declare function consume(row: number): void;
			export function copy(rows: number[], stop: boolean) {
				let result: number[] = [];
				for (const row of rows) {
					result = result.concat(row);
					` + tail + `
				}
				return result;
			}`,
	})
	file := project.File(t, "batch.ts")
	project.Engine.Scan.ProofOnlyRules = map[string]bool{"loop-copy-accumulator": false}
	reports := 0
	count := func(_ *rule.Context, _ rule.Report) { reports++ }
	return func() int {
		reports = 0
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		context.Reporter = count
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsBinaryExpression(node) {
				CheckCollectionAssignment(node, context)
			}
		})
		return reports
	}
}
