package checkrun

import (
	"slices"
	"strconv"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestBaselineCollectsSortedDistinctContextsWithoutDroppingOccurrences(t *testing.T) {
	key := baselineKey{ruleID: "example", file: "orders.ts", fingerprint: "repeated"}
	keys := []findingKey{
		{key: key, context: "warehouse"},
		{key: key, context: "accounts"},
		{key: key, context: "warehouse"},
		{key: key},
	}
	document := updatedBaseline(nil, "performance", keys, nil)
	entries := sectionEntries(document, "performance")
	if len(entries) != 1 {
		t.Fatalf("expected one fingerprint, got %d", len(entries))
	}
	if count, _ := entries[0].Number("count"); count != float64(len(keys)) {
		t.Errorf("expected all occurrences, got %v", count)
	}
	if contexts := recordedContexts(entries[0]); !slices.Equal(contexts, []string{"accounts", "warehouse"}) {
		t.Errorf("unexpected contexts %v", contexts)
	}
}

func TestBaselineFallbackUsesOnlyCopiesLeftAfterExactMatches(t *testing.T) {
	statement := func(fingerprint string) findingKey {
		return findingKey{key: baselineKey{ruleID: "example", file: "orders.ts", fingerprint: fingerprint}, context: "warehouse"}
	}
	keys := []findingKey{statement("first"), statement("second")}
	document := updatedBaseline(nil, "performance", keys, nil)
	findings := []*jsv.Object{jsv.NewObject(), jsv.NewObject(), jsv.NewObject()}
	currentKeys := []findingKey{statement("wrapped"), statement("first"), statement("new")}
	fresh, remaining := matchBaseline(document, "performance", findings, currentKeys)
	if len(fresh) != 1 || fresh[0] != findings[2] {
		t.Fatal("expected the exact copy and first rewrapped copy to claim the two recorded occurrences")
	}
	for _, key := range keys {
		if count := remaining[key.key.text()]; count != 0 {
			t.Errorf("unexpected unclaimed count %v", count)
		}
	}
}

func BenchmarkBaselineRepeatedLineContexts(benchmark *testing.B) {
	const declarations = 1024
	key := baselineKey{ruleID: "example", file: "orders.ts", fingerprint: "repeated"}
	keys := make([]findingKey, declarations)
	for index := range keys {
		keys[index] = findingKey{key: key, context: strconv.Itoa(declarations - index)}
	}
	benchmark.Run("write", func(benchmark *testing.B) {
		benchmark.ReportAllocs()
		for benchmark.Loop() {
			updatedBaseline(nil, "performance", keys, nil)
		}
	})
	benchmark.Run("match", func(benchmark *testing.B) {
		document := updatedBaseline(nil, "performance", keys, nil)
		findings := make([]*jsv.Object, len(keys))
		benchmark.ReportAllocs()
		for benchmark.Loop() {
			matchBaseline(document, "performance", findings, keys)
		}
	})
}
