package jskit

import (
	"strings"
	"testing"
)

func TestEndsInANumberHexOverflow(t *testing.T) {
	for _, tc := range []struct {
		host string
		want bool
	}{
		{"0x" + strings.Repeat("f", 20), true},
		{"0X10000000000000000", true},
		{"foo.0x" + strings.Repeat("a", 32) + ".", true},
		{"0x", true},
		{"0x1g", false},
		{"example.com", false},
	} {
		if got := EndsInANumber(tc.host); got != tc.want {
			t.Errorf("EndsInANumber(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
}
