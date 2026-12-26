package checkrun

import "testing"

func TestEmptyConfigErrorIsExpected(t *testing.T) {
	if !isExpectedCheckerError("tsconfig.json(2,11) The 'files' list in config file '/repo/tsconfig.json' is empty.") {
		t.Fatal("empty files list should not request a crash report")
	}
	if isExpectedCheckerError("tsconfig.json(2,11) internal assertion failed") {
		t.Fatal("unexpected errors should still include a crash hint")
	}
}
