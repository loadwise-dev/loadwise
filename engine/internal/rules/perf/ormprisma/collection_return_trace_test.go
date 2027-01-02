package ormprisma

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestHelperReturnTraceIsolation(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"helpers.ts": `
			declare function unknownRows(): number[];
			export function fixed(ready: boolean) {
				function unrelated() { return unknownRows(); }
				if (ready) return [1];
				return [1, 2, 3];
			}
			export function mixed(ready: boolean) {
				if (ready) return [1];
				return unknownRows();
			}`,
		"use.ts": `import { fixed, mixed } from "./helpers";
			fixed(true); fixed(false); mixed(true); mixed(false);`,
	})
	file := project.File(t, "use.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
	statements := tsx.Statements(file.AsNode())
	for _, sample := range []struct {
		statement, steps int
		want             collectionanalysis.CollectionSize
	}{
		{1, maxTraceSteps, collectionanalysis.CollectionSizeUnknown},
		{2, 0, collectionanalysis.CollectionSizeBounded},
		{2, maxTraceSteps - 1, collectionanalysis.CollectionSizeUnknown},
		{1, 0, collectionanalysis.CollectionSizeBounded},
		{3, 0, collectionanalysis.CollectionSizeUnknown},
		{4, 0, collectionanalysis.CollectionSizeUnknown},
	} {
		trace := newTrace(context)
		trace.Steps = sample.steps
		got := helperReturns(statements[sample.statement].Expression(), trace)
		if got == nil || got.Size != sample.want || sample.want == collectionanalysis.CollectionSizeBounded && (got.Count == nil || *got.Count != 3) {
			t.Fatalf("statement %d with %d steps used: got %+v, want %s", sample.statement, sample.steps, got, sample.want)
		}
	}
}
