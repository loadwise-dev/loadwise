package collectionscollection

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestCopyFirstItemPerBatch(t *testing.T) {
	const first = "for (const row of batch) { result = result.concat(row); break; }"
	for _, sample := range []struct {
		name, loop string
		want       int
	}{
		{"first per batch", "for (const batch of batches) { " + first + " }", 1},
		{"inner label", "for (const batch of batches) inner: for (const row of batch) { result = result.concat(row); break inner; }", 1},
		{"outer label", "outer: for (const batch of batches) for (const row of batch) { result = result.concat(row); break outer; }", 0},
		{"outer return", "for (const batch of batches) { " + first + " return result; }", 0},
		{"outer break", "for (const batch of batches) { " + first + " break; }", 0},
		{"fresh each batch", "for (const batch of batches) { let result: number[] = []; " + first + " }", 0},
		{"reset", "for (const batch of batches) { result = []; " + first + " }", 0},
		{"one batch", "for (const batch of [batches[0]]) { " + first + " }", 0},
		{"inner return", "for (const batch of batches) for (const row of batch) { result = result.concat(row); return result; }", 0},
	} {
		t.Run(sample.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"first.ts": `export function collect(batches: number[][]) {
					let result: number[] = [];
					` + sample.loop + `
					return result;
				}`,
			})
			file := project.File(t, "first.ts")
			project.Engine.Scan.ProofOnlyRules = map[string]bool{"loop-copy-accumulator": false}
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
			reports := 0
			context.Reporter = func(_ *rule.Context, _ rule.Report) { reports++ }
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsBinaryExpression(node) {
					CheckCollectionAssignment(node, context)
				}
			})
			if reports != sample.want {
				t.Errorf("got %d reports, want %d", reports, sample.want)
			}
		})
	}
}
