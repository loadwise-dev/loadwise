package queryloopsguard

import (
	"slices"
	"testing"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

func TestParallelReadGroupsPreserveOrderAndIdentity(t *testing.T) {
	first := jskit.NewMap[string, any]()
	first.Set("exports", []any{"z", "$value"})
	first.Set("from", "@org/pkg.v2/data")
	other := map[string]any{"from": "#db", "exports": []string{"_a", "read1"}}
	overlap := map[string]any{"from": "@org/pkg.v2/data", "exports": []any{"$value", "a"}}
	modules, err := ValidateParallelReads([]any{first, other, overlap, first})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(modules.Keys(), []string{"@org/pkg.v2/data", "#db"}) {
		t.Fatalf("module order: %v", modules.Keys())
	}
	exports, _ := modules.Get("@org/pkg.v2/data")
	if !slices.Equal(exports.Keys(), []string{"z", "$value", "a"}) {
		t.Fatalf("export order: %v", exports.Keys())
	}
	groups, _ := exports.Get("$value")
	shared, _ := exports.Get("z")
	ordered := groups.Values()
	if len(ordered) != 3 || ordered[0] == ordered[2] || !slices.Equal(ordered[1].Exports, []string{"$value", "a"}) ||
		!slices.Equal(shared.Values(), []*model.ParallelReadGroup{ordered[0], ordered[2]}) {
		t.Fatalf("unexpected group order or identity: %v", ordered)
	}
}

func TestParallelReadValidation(t *testing.T) {
	for _, raw := range []any{nil, "db", []any{}} {
		_, err := ValidateParallelReads(raw)
		if err == nil || err.Error() != "parallelReads requires a nonempty array of read groups." {
			t.Errorf("%v: %v", raw, err)
		}
	}
	for _, entry := range []any{
		nil, "db", map[string]any{},
		map[string]any{"from": "db", "exports": []any{"a", "b"}, "extra": true},
		map[string]any{"from": "../db", "exports": []any{"a", "b"}},
		map[string]any{"from": "db", "exports": []any{"a"}},
		map[string]any{"from": "db", "exports": []any{"a", "a"}},
		map[string]any{"from": "db", "exports": []any{"a", "1a"}},
		map[string]any{"from": "db", "exports": []any{"a", []any{}}},
		map[string]any{"from": "db", "exports": []any{"a", "é"}},
	} {
		_, err := ValidateParallelReads([]any{entry})
		if err == nil || err.Error() != "Each parallelReads group requires a stable module name and at least two distinct named exports." {
			t.Errorf("%v: %v", entry, err)
		}
	}
	for _, name := range []string{"@/db", "@scope/one", "#internal/v2", "db-1.0", "module/subpath"} {
		if !isStableModuleName(name) {
			t.Errorf("rejected stable module %q", name)
		}
	}
	for _, name := range []string{"./db", "lib//file", "@org/", "db\n", "/absolute", "db/é"} {
		if isStableModuleName(name) {
			t.Errorf("accepted unstable module %q", name)
		}
	}
}
