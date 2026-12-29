package text

import (
	"strings"
	"testing"
)

func intPtr(n int) *int { return &n }

func TestCheckTextTTYTruncation(t *testing.T) {
	var body strings.Builder
	for i := 0; i < 60; i++ {
		body.WriteString("finding line detail\n")
	}
	runs := []*ChildRun{
		{Code: 1, Stdout: body.String(), FindingCount: intPtr(20)},
	}
	options := CheckOptions{
		Selected: []Checker{{Name: "perf", Title: "Performance", JSONKey: "performance"}},
		Columns:  100,
	}

	out, _ := CheckText(options, runs, 1)
	if !strings.Contains(out, "Summary") {
		t.Fatalf("expected Summary header in TTY mode, got:\n%s", out)
	}
	if !strings.Contains(out, "truncated for terminal readability") {
		t.Fatalf("expected truncation notice in TTY mode, got:\n%s", out)
	}
	if !strings.Contains(out, "Tip: use --verbose for full output") {
		t.Fatalf("expected tip line in TTY mode, got:\n%s", out)
	}

	// Non-TTY stays full output.
	nonTTY := options
	nonTTY.Columns = 0
	fullNonTTY, _ := CheckText(nonTTY, runs, 1)
	if strings.Contains(fullNonTTY, "truncated for terminal readability") {
		t.Fatalf("non-TTY output must not truncate")
	}

	// --verbose disables truncation even on TTY.
	verbose := options
	verbose.Verbose = true
	fullVerbose, _ := CheckText(verbose, runs, 1)
	if strings.Contains(fullVerbose, "truncated for terminal readability") {
		t.Fatalf("--verbose output must not truncate")
	}

	// <= 15 findings stays full output even on TTY.
	smallRuns := []*ChildRun{
		{Code: 1, Stdout: body.String(), FindingCount: intPtr(15)},
	}
	smallOut, _ := CheckText(options, smallRuns, 1)
	if strings.Contains(smallOut, "truncated for terminal readability") {
		t.Fatalf("<= 15 findings must not truncate")
	}
}
