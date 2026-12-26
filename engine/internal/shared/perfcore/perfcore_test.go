package perfcore

import (
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

func TestPlanBatchesKeepsPackagesTogetherAndSorted(t *testing.T) {
	sizes := map[string]int{"b/1": 10, "b/2": 10, "a/1": 10, "a/2": 10, "c/1": 40}
	packageOf := func(file string) string { return file[:1] }
	inputs := []string{"b/2", "c/1", "a/2", "b/1", "a/1"}
	whole := planBatches(batchPlanInput{inputs: inputs, sizeOf: func(file string) int { return sizes[file] }, packageOf: packageOf, limit: 1000})
	if !reflect.DeepEqual(whole, [][]string{inputs}) {
		t.Fatalf("under the budget the input stays one batch: %v", whole)
	}
	split := planBatches(batchPlanInput{inputs: inputs, sizeOf: func(file string) int { return sizes[file] }, packageOf: packageOf, limit: 40})
	want := [][]string{{"a/1", "a/2", "b/1", "b/2"}, {"c/1"}}
	if !reflect.DeepEqual(split, want) {
		t.Fatalf("got %v, want %v", split, want)
	}
}

func TestPlanBatchesCutsALargePackageAlongSortedOrder(t *testing.T) {
	inputs := []string{"p/3", "p/1", "p/2"}
	batches := planBatches(batchPlanInput{inputs: inputs, sizeOf: func(string) int { return 30 }, packageOf: func(string) string { return "p" }, limit: 40, retainedBytes: 0})
	// batchLimit is max(1, 10, 40) = 40, so one file per batch.
	want := [][]string{{"p/1"}, {"p/2"}, {"p/3"}}
	if !reflect.DeepEqual(batches, want) {
		t.Fatalf("got %v, want %v", batches, want)
	}
}

func TestPlanConfigBatchesNotesAndRetainedFacts(t *testing.T) {
	sizes := map[string]int{"fact.ts": 20, "plain.ts": 20, "types.d.ts": 5}
	texts := map[string]string{"fact.ts": `import helmet from "helmet"`, "plain.ts": "export {}"}
	allInputs := jskit.NewSet("fact.ts", "plain.ts")
	plan := PlanConfigBatches(nil, ConfigBatchPlanInput{
		Roots:      []string{"fact.ts", "plain.ts", "types.d.ts"},
		Inputs:     []string{"fact.ts", "plain.ts"},
		AllInputs:  allInputs,
		ConfigName: "tsconfig.json",
		PackageOf:  func(file string) string { return file },
		ReadFile:   func(file string) (string, bool) { text, ok := texts[file]; return text, ok },
		SizeOf:     func(file string) int { return sizes[file] },
		Limit:      40,
	})
	if !reflect.DeepEqual(plan.RetainedFacts.Values(), []string{"fact.ts"}) {
		t.Fatalf("retained facts: %v", plan.RetainedFacts.Values())
	}
	if len(plan.Batches) != 2 {
		t.Fatalf("batches: %v", plan.Batches)
	}
	wantNote := "Note: tsconfig.json: analysed in 2 batches to fit memory; cross-file findings between batches may be missing."
	if len(plan.Notes) == 0 || plan.Notes[0] != wantNote {
		t.Fatalf("notes: %v", plan.Notes)
	}
}

func TestBatchRootsKeepsOutOfScopeRootsFactsAndTheBatch(t *testing.T) {
	roots := []string{"types.d.ts", "a.ts", "b.ts", "c.ts"}
	got := BatchRoots(roots, jskit.NewSet("a.ts", "b.ts", "c.ts"), jskit.NewSet("b.ts"), jskit.NewSet("c.ts"))
	if !reflect.DeepEqual(got, []string{"types.d.ts", "b.ts", "c.ts"}) {
		t.Fatalf("got %v", got)
	}
	if got := BatchRoots(roots, jskit.NewSet("a.ts"), jskit.NewSet[string](), nil); !reflect.DeepEqual(got, []string{"types.d.ts", "b.ts", "c.ts"}) {
		t.Fatalf("got %v", got)
	}
}
