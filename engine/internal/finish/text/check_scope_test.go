package text

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
)

func TestCheckTextFormatsWindowsLinesLikeUnixLines(t *testing.T) {
	options := CheckOptions{Selected: []Checker{{Name: "perf", Title: "Performance"}}, Color: true, Columns: 30}
	report := "src/測試.ts:2:1 [slow-loop] high: Réduire le nombre de requêtes.\n" +
		"1 source file(s) checked, 1 finding(s).\n" + data.Get().Rules.SkippedRulesNote + "\n"
	format := func(content string) string {
		output, _ := CheckText(options, []*ChildRun{checkRunWith(1, content, 1, false)}, 1)
		return output
	}
	want := format(report)
	if got := format(strings.ReplaceAll(report, "\n", "\r\n")); got != want {
		t.Fatalf("Windows output %q differs from Unix output %q", got, want)
	}
}

func TestCheckTextShowsCoverageOnce(t *testing.T) {
	options := CheckOptions{Selected: []Checker{
		{Name: "perf", Title: "Performance"},
		{Name: "rel", Title: "Reliability"},
		{Name: "a11y", Title: "Accessibility"},
	}}
	note := data.Get().Rules.SkippedRulesNote + "\n"
	runs := []*ChildRun{
		checkRunWith(0, "1 file checked, 0 findings.\n"+note, 0, false),
		checkRunWith(0, "1 file checked, 0 findings.\n"+note, 0, false),
		{NotApplicable: "no-frontend-sources"},
	}
	stdout, _ := CheckText(options, runs, 0)
	want := "== Performance ==\n1 file checked, 0 findings.\n\n" +
		"== Reliability ==\n1 file checked, 0 findings.\n\n" +
		"Accessibility skipped (no frontend sources).\n\n" +
		"Total: 0 findings.\nUnproven rules were not run. Run loadwise check --all-findings to include them.\n"
	if stdout != want {
		t.Fatalf("got %q, want %q", stdout, want)
	}
	if !strings.Contains(runs[0].Stdout, note) {
		t.Fatal("combined output mutated the checker report")
	}
	runs[0] = checkRunWith(1, "1 file checked, 1 finding.\n", 1, false)
	stdout, _ = CheckText(CheckOptions{Selected: options.Selected[:1]}, runs[:1], 1)
	if strings.Contains(stdout, "Unproven") || !strings.Contains(stdout, "loadwise-reviewed <rule-id> -- <reason>") {
		t.Fatalf("unexpected full coverage guidance %q", stdout)
	}
}
