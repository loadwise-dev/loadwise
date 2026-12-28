package checkrun

import (
	"strings"
	"testing"
)

func TestChildFailureNamesTheCheckerOnlyForItsOwnFailures(t *testing.T) {
	setup := childFailure{message: "No inputs were found in config file 'x'."}
	if got := setup.describe([]string{"perf", "rel"}); got != setup.message {
		t.Fatalf("setup error = %q", got)
	}
	internal := childFailure{message: "a markup scan the engine failed", internal: true}
	want := "The performance, reliability and security checkers failed: a markup scan the engine failed"
	if got := internal.describe([]string{"perf", "rel", "sec"}); got != want {
		t.Fatalf("internal error = %q", got)
	}
}

func TestUnexpectedCheckerErrorsSayHowToReportThem(t *testing.T) {
	expected := failedRun(nil, "Project config does not exist: x")
	unexpected := failedRun(nil, "Cannot read file 'x'.")
	if strings.Contains(expected.Stderr, unexpectedErrorNote) || !strings.Contains(unexpected.Stderr, unexpectedErrorNote) {
		t.Fatalf("expected = %q, unexpected = %q", expected.Stderr, unexpected.Stderr)
	}
}
