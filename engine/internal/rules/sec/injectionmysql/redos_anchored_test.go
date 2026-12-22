package injectionmysql

import "testing"

// test/shared/analysis/execution-context.test.ts: an anchored pattern with a trailing dot run is not catastrophic.
func TestAnchoredTrailingDotPatternsAreNotCatastrophic(t *testing.T) {
	for _, test := range []struct {
		source, flags string
		catastrophic  bool
	}{
		{`^[Bb][Ee][Aa][Rr][Ee][Rr]\s+(.+)$`, "", false},
		{`^Bearer[ \t]+(.+)$`, "i", false},
		{`^(a+)+$`, "", true},
	} {
		if got := backtrackingKind(test.source, test.flags) != ""; got != test.catastrophic {
			t.Errorf("%s: %v", test.source, got)
		}
	}
}
