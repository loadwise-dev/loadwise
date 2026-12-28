package filesindex

import (
	"math"
	"math/big"
	"testing"
)

func stringOf(text string) literal   { return literal{kind: stringLiteral, text: text} }
func numberOf(value float64) literal { return numberLiteralOf(value) }
func bigIntOf(value int64) literal   { return literal{kind: bigIntLiteral, bigint: big.NewInt(value)} }

func TestLooseEquals(t *testing.T) {
	cases := []struct {
		name  string
		left  literal
		right literal
		want  bool
	}{
		{"null equals undefined", literal{kind: nullLiteral}, literal{kind: undefinedLiteral}, true},
		{"null differs from zero", literal{kind: nullLiteral}, numberOf(0), false},
		{"empty string equals zero", stringOf(""), numberOf(0), true},
		{"numeric string equals number", stringOf(" 5 "), numberOf(5), true},
		{"true equals one", literal{kind: booleanLiteral, boolean: true}, numberOf(1), true},
		{"false equals empty string", literal{kind: booleanLiteral}, stringOf(""), true},
		{"bigint equals number", bigIntOf(2), numberOf(2), true},
		{"bigint differs from fraction", bigIntOf(2), numberOf(2.5), false},
		{"bigint equals string", bigIntOf(16), stringOf("0x10"), true},
		{"NaN never equals", numberOf(math.NaN()), numberOf(math.NaN()), false},
	}
	for _, testCase := range cases {
		if got := looseEquals(testCase.left, testCase.right); got != testCase.want {
			t.Errorf("%s: looseEquals = %v, want %v", testCase.name, got, testCase.want)
		}
	}
}

func TestLessThan(t *testing.T) {
	cases := []struct {
		name        string
		left        literal
		right       literal
		wantResult  bool
		wantDefined bool
	}{
		{"strings compare by code unit", stringOf("10"), stringOf("9"), true, true},
		{"string against number is numeric", stringOf("10"), numberOf(9), false, true},
		{"NaN is undefined", numberOf(math.NaN()), numberOf(1), false, false},
		{"bigint against number", bigIntOf(1), numberOf(1.5), true, true},
		{"number against bigint", numberOf(2.5), bigIntOf(2), false, true},
		{"unparsable string against bigint", stringOf("x"), bigIntOf(2), false, false},
	}
	for _, testCase := range cases {
		result, defined := lessThan(testCase.left, testCase.right)
		if result != testCase.wantResult || defined != testCase.wantDefined {
			t.Errorf("%s: lessThan = (%v, %v), want (%v, %v)", testCase.name, result, defined, testCase.wantResult, testCase.wantDefined)
		}
	}
}

func TestStringToBigInt(t *testing.T) {
	if parsed, ok := stringToBigInt("  "); !ok || parsed.Sign() != 0 {
		t.Errorf("blank string should be 0n, got %v %v", parsed, ok)
	}
	if parsed, ok := stringToBigInt("-12"); !ok || parsed.Int64() != -12 {
		t.Errorf("signed decimal should parse, got %v %v", parsed, ok)
	}
	if _, ok := stringToBigInt("0x-1"); ok {
		t.Error("signed hexadecimal must not parse")
	}
	if _, ok := stringToBigInt("1.5"); ok {
		t.Error("fraction must not parse")
	}
}

func TestLiteralTruthy(t *testing.T) {
	if literalTruthy(numberOf(math.NaN())) || literalTruthy(stringOf("")) || literalTruthy(bigIntOf(0)) {
		t.Error("NaN, empty string and 0n are falsy")
	}
	if !literalTruthy(stringOf("0")) || !literalTruthy(numberOf(-1)) {
		t.Error("non-empty string and non-zero number are truthy")
	}
}

func TestIsWholePathSegment(t *testing.T) {
	if !isWholePathSegment("/api/", "/more") || !isWholePathSegment("/api/", "?q=") {
		t.Error("slash before and slash or query after is a whole segment")
	}
	if isWholePathSegment("/api", "/more") || isWholePathSegment("/api/", "x") {
		t.Error("partial segments are not whole")
	}
}
