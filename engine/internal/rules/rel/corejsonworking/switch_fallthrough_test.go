package corejsonworking

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func str(value string) CaseValue  { return CaseValue{Kind: CaseValueString, String: value} }
func num(value float64) CaseValue { return CaseValue{Kind: CaseValueNumber, Number: value} }

func TestCompareUsesUTF16CodeUnitOrder(t *testing.T) {
	// The surrogate 0xD83D is below 0xFF5E in UTF-16, while the UTF-8 bytes of U+1F600 sort above those of U+FF5E.
	result := compare(ast.KindLessThanToken, str("\U0001F600"), str("\uFF5E"))
	if result == nil || !*result {
		t.Fatal("a surrogate pair must sort before U+FF5E, as in JavaScript")
	}
}

func TestCompareOperators(t *testing.T) {
	cases := []struct {
		operator    ast.Kind
		left, right CaseValue
		want        *bool
	}{
		{ast.KindEqualsEqualsEqualsToken, num(1), num(1), boolPointer(true)},
		{ast.KindExclamationEqualsToken, str("a"), str("b"), boolPointer(true)},
		{ast.KindLessThanEqualsToken, num(2), num(2), boolPointer(true)},
		{ast.KindGreaterThanToken, num(2), num(3), boolPointer(false)},
		{ast.KindGreaterThanEqualsToken, str("b"), str("a"), boolPointer(true)},
		{ast.KindPlusToken, num(1), num(1), nil},
	}
	for index, test := range cases {
		got := compare(test.operator, test.left, test.right)
		if (got == nil) != (test.want == nil) || (got != nil && *got != *test.want) {
			t.Errorf("case %d: got %v, want %v", index, got, test.want)
		}
	}
}

func boolPointer(value bool) *bool { return &value }

func TestKeepValuesReturnsTheSameSetWhenNothingIsDropped(t *testing.T) {
	values := jskit.NewSet(str("a"), str("b"))
	if keepValues(values, func(CaseValue) bool { return true }) != values {
		t.Fatal("an unchanged set must keep its identity")
	}
	kept := keepValues(values, func(value CaseValue) bool { return value.String == "a" })
	if kept == values || kept.Len() != 1 || !kept.Has(str("a")) {
		t.Fatal("a narrowed set is new")
	}
}

func TestValuesInArmKeepsUnknownAndMatching(t *testing.T) {
	guard := CaseGuard(func(value CaseValue) *bool {
		if value.Kind == CaseValueUndefined {
			return nil
		}
		return boolPointer(value.String == "a")
	})
	values := jskit.NewSet(str("a"), str("b"), CaseValue{})
	inTrueArm := ValuesInArm(guard, values, true).Values()
	if len(inTrueArm) != 2 || inTrueArm[0] != str("a") || inTrueArm[1] != (CaseValue{}) {
		t.Fatalf("true arm = %v", inTrueArm)
	}
	proven := ValuesProvenFor(guard, values, false).Values()
	if len(proven) != 1 || proven[0] != str("b") {
		t.Fatalf("proven false = %v", proven)
	}
}

func TestLeaveClauseNarrowsHolders(t *testing.T) {
	previous := NoFallthrough()
	EnterClause(previous, str("a"), jskit.NewSet[any]("fact"))
	EnterClause(previous, str("b"), jskit.NewSet[any]())
	surviving := jskit.NewSet(str("a"))
	next := LeaveClause(previous, jskit.NewSet[any]("fact"), surviving, jskit.NewMap[any, *jskit.Set[*jskit.Set[CaseValue]]]())
	if next.Values == previous.Values || next.Values.Len() != 1 {
		t.Fatal("narrowed values are a copy of the survivors")
	}
	holding, found := next.Holders.Get("fact")
	if !found || holding.Len() != 1 || !holding.Has(str("a")) {
		t.Fatal("only a surviving value still holds the fact")
	}
	unchanged := LeaveClause(previous, jskit.NewSet[any](), previous.Values, jskit.NewMap[any, *jskit.Set[*jskit.Set[CaseValue]]]())
	if unchanged.Values != previous.Values {
		t.Fatal("without narrowing the values are shared")
	}
}

func TestIsElementKey(t *testing.T) {
	cases := map[string]bool{"0": true, "7": true, "10": true, "007": false, "-1": false, "1.5": false, "1e3": false, "": false, "9007199254740991": true, "9007199254740992": false, "length": false}
	for key, want := range cases {
		if got := isElementKey(key); got != want {
			t.Errorf("isElementKey(%q) = %v, want %v", key, got, want)
		}
	}
}

func TestIsArrayIndexKey(t *testing.T) {
	cases := map[string]bool{"0": true, "4294967294": true, "4294967295": false, "01": false, "-0": false, "1.0": false, "x": false, "NaN": false}
	for key, want := range cases {
		if got := isArrayIndexKey(key); got != want {
			t.Errorf("isArrayIndexKey(%q) = %v, want %v", key, got, want)
		}
	}
}
