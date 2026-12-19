package queryloopsquery

import (
	"math"
	"testing"
)

func TestHasModuleScriptExtension(t *testing.T) {
	cases := map[string]bool{
		"/a/b.mjs": true, "/a/b.MTS": true, "/a/b.mTs": true, "/a/b.ts": false, "/a/b.cjs": false, "x.mjsx": false, "mjs": false,
	}
	for fileName, expected := range cases {
		if actual := hasModuleScriptExtension(fileName); actual != expected {
			t.Errorf("hasModuleScriptExtension(%q) = %v, want %v", fileName, actual, expected)
		}
	}
}

func TestPositiveSafeInteger(t *testing.T) {
	cases := []struct {
		value    float64
		expected bool
	}{
		{1, true}, {0, false}, {-1, false}, {1.5, false}, {math.NaN(), false}, {math.Inf(1), false},
		{9007199254740991, true}, {9007199254740992, false},
	}
	for _, testCase := range cases {
		if actual := positiveSafeInteger(testCase.value); actual != testCase.expected {
			t.Errorf("positiveSafeInteger(%v) = %v, want %v", testCase.value, actual, testCase.expected)
		}
	}
}

func TestCanonicalArrayIndex(t *testing.T) {
	cases := map[string]bool{"0": true, "7": true, "10": true, "07": false, "-1": false, "1.0": false, "": false, "1\n": false}
	for text, expected := range cases {
		if actual := canonicalArrayIndex.MatchString(text); actual != expected {
			t.Errorf("canonicalArrayIndex(%q) = %v, want %v", text, actual, expected)
		}
	}
}
