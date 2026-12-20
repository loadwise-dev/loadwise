package membership

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestMembershipBound(t *testing.T) {
	cases := []struct {
		operator ast.Kind
		bound    string
		bounded  bool
	}{
		{ast.KindExclamationEqualsEqualsToken, "-1", true},
		{ast.KindGreaterThanToken, "-1", true},
		{ast.KindGreaterThanEqualsToken, "0", true},
		{ast.KindLessThanToken, "0", true},
		{ast.KindLessThanEqualsToken, "", false},
	}
	for _, testCase := range cases {
		bound, bounded := membershipBound(testCase.operator)
		if bound != testCase.bound || bounded != testCase.bounded {
			t.Errorf("membershipBound(%v) = %q, %v; want %q, %v", testCase.operator, bound, bounded, testCase.bound, testCase.bounded)
		}
	}
}

func TestJavaScriptNumberString(t *testing.T) {
	cases := map[string]float64{
		"0": 0, "1000": 1000, "0.5": 0.5, "1e+21": 1e21, "1e-7": 1e-7, "0.000001": 1e-6, "-3": -3,
	}
	for want, number := range cases {
		if got := javaScriptNumberString(number); got != want {
			t.Errorf("javaScriptNumberString(%v) = %q; want %q", number, got, want)
		}
	}
}

func TestNumericKey(t *testing.T) {
	cases := map[string]string{"1_000": "1000", "1e3": "1000", "2.50": "2.5", "abc": "NaN"}
	for text, want := range cases {
		if got := numericKey(text); got != want {
			t.Errorf("numericKey(%q) = %q; want %q", text, got, want)
		}
	}
}

func TestBigIntString(t *testing.T) {
	cases := map[string]string{"010": "10", "0x10": "16", "0b11": "3", "0o17": "15", "42": "42"}
	for digits, want := range cases {
		if got := bigIntString(digits); got != want {
			t.Errorf("bigIntString(%q) = %q; want %q", digits, got, want)
		}
	}
}

func TestSmallConfigSuffixPattern(t *testing.T) {
	cases := map[string]bool{
		"providers": true, "allowedOrigins": true, "hosts": true, "userRoles": true,
		"myproviders": false, "rolesList": false, "items": false,
	}
	for name, want := range cases {
		if got := smallConfigSuffixPattern.MatchString(name); got != want {
			t.Errorf("smallConfigSuffixPattern(%q) = %v; want %v", name, got, want)
		}
	}
}

func TestSettingKeyPattern(t *testing.T) {
	cases := map[string]bool{"ALLOWED_ORIGINS": true, "A1": true, "allowed": false, "1A": false, "": false}
	for key, want := range cases {
		if got := settingKeyPattern.MatchString(key); got != want {
			t.Errorf("settingKeyPattern(%q) = %v; want %v", key, got, want)
		}
	}
}
