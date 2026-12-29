package ormresolverslibrary

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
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

func TestIntegerKeyValueMalformedBigInt(t *testing.T) {
	for _, test := range []struct {
		expr string
		want string
		ok   bool
	}{
		{"42n", "42", true},
		{"-42n", "-42", true},
		{"0x10n", "16", true},
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/bigint.ts", Path: "/bigint.ts"}, "("+test.expr+");", core.ScriptKindTS)
		expr := file.Statements.Nodes[0].Expression().Expression()
		got, ok := integerKeyValue(expr)
		if got != test.want || ok != test.ok {
			t.Errorf("integerKeyValue(%s) = (%q, %v), want (%q, %v)", test.expr, got, ok, test.want, test.ok)
		}
	}
	var factory ast.NodeFactory
	for _, raw := range []string{"", "n", "0xn", "0xZZn", "12.3n"} {
		node := factory.NewBigIntLiteral(raw, 0)
		got, ok := integerKeyValue(node)
		if got != "" || ok {
			t.Errorf("integerKeyValue(BigIntLiteral(%q)) = (%q, %v), want (\"\", false)", raw, got, ok)
		}
	}
}
