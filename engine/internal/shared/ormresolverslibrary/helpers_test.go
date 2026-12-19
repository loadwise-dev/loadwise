package ormresolverslibrary

import (
	"testing"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

func TestFoldedIdentity(t *testing.T) {
	cases := map[string]string{
		"s:Éa":      "s:ea",
		"s:A":       "s:a",
		"s:e\u0301": "s:e",
		"oid:ff":    "oid:ff",
	}
	for input, want := range cases {
		if got := foldedIdentity(input); got != want {
			t.Errorf("foldedIdentity(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestIsSafeInteger(t *testing.T) {
	if !isSafeInteger(9007199254740991) || isSafeInteger(9007199254740992) || isSafeInteger(1.5) {
		t.Fatal("isSafeInteger boundary")
	}
}

func TestCacheWithinReusesScopeCache(t *testing.T) {
	caches := map[string]map[int]string{}
	CacheWithin(caches, "program")[1] = "one"
	if got := CacheWithin(caches, "program")[1]; got != "one" {
		t.Fatalf("cache not reused: %q", got)
	}
	if len(CacheWithin(caches, "other")) != 0 {
		t.Fatal("scopes share a cache")
	}
}

func TestFilterGroupsSplitsAtOr(t *testing.T) {
	terms := []model.FilterTerm{
		{Kind: model.FilterTermKindColumn, Name: "a"},
		{Kind: model.FilterTermKindOr},
		{Kind: model.FilterTermKindOr},
		{Kind: model.FilterTermKindColumn, Name: "b"},
		{Kind: model.FilterTermKindNullPredicate},
	}
	groups := filterGroups(terms)
	if len(groups) != 2 || len(groups[0]) != 1 || len(groups[1]) != 2 {
		t.Fatalf("groups = %v", groups)
	}
	if len(filterGroups(nil)) != 0 {
		t.Fatal("empty terms must give no group")
	}
}

func TestPinsAnyUniqueKey(t *testing.T) {
	none := jskit.NewSet[string]()
	if !pinsAnyUniqueKey(jskit.NewSet("a", "b"), [][]string{{"a", "b"}}, none, true) {
		t.Fatal("composite key")
	}
	if pinsAnyUniqueKey(jskit.NewSet("a"), [][]string{{"a", "b"}}, none, true) {
		t.Fatal("partial composite key")
	}
	if !pinsAnyUniqueKey(jskit.NewSet("id"), nil, none, true) || pinsAnyUniqueKey(jskit.NewSet("id"), nil, none, false) {
		t.Fatal("id fallback")
	}
	if !pinsAnyUniqueKey(jskit.NewSet("_id"), nil, none, false) || pinsAnyUniqueKey(jskit.NewSet("_id"), nil, jskit.NewSet("_id"), false) {
		t.Fatal("_id and non-unique columns")
	}
	// An empty key set is vacuously pinned, like `[].every`.
	if !pinsAnyUniqueKey(none, [][]string{{}}, none, true) {
		t.Fatal("empty key set")
	}
}

func TestLoopMessage(t *testing.T) {
	if got := LoopMessage("save", "Prisma", false); got[:30] != "save() can open a Prisma trans" {
		t.Fatalf("message = %q", got)
	}
}
