package checkrun

import (
	"testing"
	"time"
)

func TestCheckerTimeoutTakesAPositiveWholeNumber(t *testing.T) {
	for value, want := range map[string]time.Duration{
		"": 0, "0": 0, "-1": 0, "1.5": 0, "1s": 0,
		" 1500 ":               1500 * time.Millisecond,
		"99999999999999999999": maxTimeoutMilliseconds * time.Millisecond,
	} {
		if got := checkerTimeout(func(string) string { return value }); got != want {
			t.Errorf("checkerTimeout(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestTimedOutNamesTheCheckersAndTheVariable(t *testing.T) {
	want := "The Performance and Security checkers did not finish within 5 ms (LOADWISE_CHECKER_TIMEOUT_MS) and was stopped. " +
		"Raise or unset LOADWISE_CHECKER_TIMEOUT_MS, or narrow the scan with --workspace or --only."
	if got := timedOut([]string{"perf", "sec"}, 5*time.Millisecond); got.Message != want || got.ExitCode != invalidInputCode {
		t.Errorf("got %d %q", got.ExitCode, got.Message)
	}
}
