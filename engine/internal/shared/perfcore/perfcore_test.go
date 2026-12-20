package perfcore

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestRelativeRelatedUsesProgramDirectory(t *testing.T) {
	const location = "/work/shared/handler.ts"
	original := rule.NewObject().Set("file", location)
	relative := rule.NewObject().Set("file", "local.ts")
	got := relativeRelated("/work/project", []*rule.Object{original, relative}).([]*rule.Object)
	if got[0].String("file") != "../shared/handler.ts" || original.String("file") != location || got[1] != relative {
		t.Fatalf("related = %v, original = %v", got, original)
	}
}

func TestCachePathTestProbesOnce(t *testing.T) {
	calls := 0
	cached := CachePathTest(func(filename string) bool {
		calls++
		return filename == "a"
	})
	for range 2 {
		if !cached("a") || cached("b") {
			t.Fatal("cached results differ from the probe")
		}
	}
	if calls != 2 {
		t.Fatalf("probe ran %d times, want 2", calls)
	}
}

func TestCacheFileTextCachesMissesAndUsesPreRead(t *testing.T) {
	reads := 0
	read := func(filename string) (string, bool) {
		reads++
		return "text of " + filename, filename != "missing"
	}
	preReadText := "pre-read"
	cached := CacheFileText(read, map[string]*string{CanonicalFileName(absolute(t, "pre.ts")): &preReadText})
	if text, ok := cached("x"); !ok || text != "text of x" {
		t.Fatalf("got %q %v", text, ok)
	}
	cached("x")
	if _, ok := cached("missing"); ok {
		t.Fatal("a missing file reads as present")
	}
	cached("missing")
	if reads != 2 {
		t.Fatalf("read %d times, want 2", reads)
	}
	if text, ok := cached("pre.ts"); !ok || text != "pre-read" {
		t.Fatalf("pre-read text not used: %q %v", text, ok)
	}
	if reads != 2 {
		t.Fatal("a pre-read file was read again")
	}
}

func absolute(t *testing.T, file string) string {
	t.Helper()
	resolved, err := filepath.Abs(file)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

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

func TestSharedLibsParsesOncePerBucketAndEvictsTheOldest(t *testing.T) {
	sharedLibs := CreateSharedLibs(DocMode)
	options := ast.SourceFileParseOptions{FileName: "/lib.d.ts", Path: "/lib.d.ts"}
	oldOptions := ast.SourceFileParseOptions{FileName: "/old.d.ts", Path: "/old.d.ts"}
	sharedLibs.Snapshots["/old.d.ts"] = "declare const b: 1"
	sharedLibs.Snapshots["/lib.d.ts"] = "declare const a: 1"
	sharedLibs.Acquire("/old.d.ts", &core.CompilerOptions{Target: core.ScriptTargetES2020}, "declare const b: 1", oldOptions)
	first := sharedLibs.Acquire("/lib.d.ts", &core.CompilerOptions{Target: core.ScriptTargetES2021}, "declare const a: 1", options)
	again := sharedLibs.Acquire("/lib.d.ts", &core.CompilerOptions{Target: core.ScriptTargetES2021}, "declare const a: 1", options)
	if first != again {
		t.Fatal("the same bucket parses a document twice")
	}
	other := sharedLibs.Acquire("/lib.d.ts", &core.CompilerOptions{Target: core.ScriptTargetES2022}, "declare const a: 1", options)
	if other == first {
		t.Fatal("different settings share a parse")
	}
	if sharedLibs.liveBuckets.Len() != maxLiveRegistryKeys {
		t.Fatalf("%d live buckets", sharedLibs.liveBuckets.Len())
	}
	if _, kept := sharedLibs.Snapshots["/old.d.ts"]; kept {
		t.Fatal("the snapshot of an evicted bucket stays")
	}
	if _, kept := sharedLibs.Snapshots["/lib.d.ts"]; !kept {
		t.Fatal("the snapshot of a live bucket was dropped")
	}
}

func TestAnalysisOptionsReturnsAFreshCopy(t *testing.T) {
	first, second := AnalysisOptions(), AnalysisOptions()
	first.IgnoreDeprecations = "changed"
	if second.IgnoreDeprecations != "6.0" || second.NoEmit != core.TSTrue {
		t.Fatalf("%+v", second)
	}
}
