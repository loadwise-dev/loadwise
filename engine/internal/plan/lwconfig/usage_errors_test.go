package lwconfig

import (
	"errors"
	"strings"
	"testing"
)

func TestCheckSuggestsOptionsNormalizedBeforeParsing(t *testing.T) {
	root := t.TempDir()
	for _, typo := range []struct{ argument, suggestion string }{
		{"--concurency=2", "--concurrency"},
		{"--all-finding", "--all-findings"},
	} {
		_, err := ParseCommandLine([]string{"check", typo.argument}, root, func(string) string { return "" })
		var invalid *Error
		if !errors.As(err, &invalid) || invalid.ExitCode() != 2 || !strings.Contains(invalid.Stderr(), "Did you mean "+typo.suggestion+"?") {
			t.Errorf("%s should suggest %s, got %v", typo.argument, typo.suggestion, err)
		}
	}
}

func TestCheckArgumentErrorsAreUsageErrors(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{
		{"--only", ""}, {"--skip", strings.Join(CheckerNames, ",")}, {"--only", "missing"},
		{"--only", "perf", "--skip", "rel"}, {"--config", ""}, {"--baseline="},
		{"--baseline", "--write-baseline"}, {"--write-baseline", "--staged"},
		{"--format", "bad"}, {"--json", "--format", "text"}, {"--confidence", "--format", "sarif"},
		{"--review", "--format", "text"}, {"--fail-on", "none"}, {"--min-impact", "tiny"},
		{"--watch", "--review"}, {"--watch", "--format", "sarif"}, {"--fix"},
		{"--uncommitted", "--staged"}, {"--staged", "--changed-since", "main"},
		{"--nonsense"}, {"-Z"}, {"--only"}, {"missing"}, {"one", "two"},
	} {
		_, err := ParseCommandLine(append([]string{"check"}, args...), root, func(string) string { return "" })
		var invalid *Error
		if !errors.As(err, &invalid) || !invalid.Usage || invalid.ExitCode() != 2 || strings.Contains(invalid.Stderr(), unexpectedErrorNote) {
			t.Errorf("%q should be a usage error, got %#v", args, err)
		}
	}
	if !strings.Contains(newError("unexpected internal failure").Stderr(), unexpectedErrorNote) {
		t.Error("unexpected errors still need the crash-report hint")
	}
}
