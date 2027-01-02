package text

import (
	"strings"
	"testing"
)

func intPtr(n int) *int { return &n }

func TestCompactSummaryDistinguishesMissingAndPartialCounts(t *testing.T) {
	options := CheckOptions{
		Columns: 100,
		Selected: []Checker{
			{Title: "Performance"}, {Title: "Reliability"}, {Title: "Maintainability"},
			{Title: "Security"}, {Title: "Accessibility"},
		},
	}
	runs := []*ChildRun{
		{Code: thresholdMetCode, FindingCount: intPtr(16)},
		{Code: invalidInputCode, Stderr: "Could not read project.\n"},
		{FindingCount: intPtr(1), ScriptsLeftOut: true},
		{FindingCount: intPtr(0)},
		{},
	}
	output, _ := CheckText(options, runs, invalidInputCode)
	summary, _, _ := strings.Cut(output, "\n\n")
	want := "== Summary ==\n  Performance: 16 findings\n  Reliability: failed\n" +
		"  Maintainability: 1 finding (incomplete)\n  Security: 0 findings\n  Accessibility: count unavailable"
	if summary != want {
		t.Fatalf("got %q, want %q", summary, want)
	}
}

func TestCompactSectionsKeepCheckerSummariesAndFilterNotes(t *testing.T) {
	details := strings.Repeat("finding line detail\n", 50)
	reliability := details + "4 file(s) checked, 9 finding(s), 2 enforced by --fail-on contract.\n" +
		HiddenFindingsLine(3.0) + "\n1 finding(s) are warnings and do not affect the exit code.\n"
	maintainability := details + "7 source file(s), 8 finding(s), 1 contract finding(s).\n" +
		HiddenFindingsLine(1.0) + "\n5 baseline findings hidden.\n"
	runs := []*ChildRun{checkRunWith(1, reliability, 9, false), checkRunWith(1, maintainability, 8, false)}
	options := CheckOptions{Columns: 100, Selected: []Checker{{Title: "Reliability"}, {Title: "Maintainability"}}}
	for _, color := range []bool{false, true} {
		options.Color = color
		output, _ := CheckText(options, runs, 1)
		for _, want := range []string{
			"Reliability: 4 files checked, 9 findings, 2 enforced by --fail-on contract.",
			"Reliability: 3 lower-confidence findings hidden: add --all-findings",
			"Reliability: 1 finding is a warning and does not affect the exit code.",
			"Maintainability: 7 source files, 8 findings, 1 contract finding.",
			"Maintainability: 1 lower-confidence finding hidden: add --all-findings",
			"5 baseline findings hidden.", "Total: 17 findings.",
		} {
			if strings.Count(output, want) != 1 {
				t.Fatalf("expected exactly one %q in:\n%s", want, output)
			}
		}
		if strings.Count(output, "truncated for terminal readability") != 2 ||
			strings.Count(output, "finding line detail") != 2*(ttyMaxLinesPerChecker-3) {
			t.Fatalf("summaries must fit within each checker’s line budget:\n%s", output)
		}
	}
}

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
