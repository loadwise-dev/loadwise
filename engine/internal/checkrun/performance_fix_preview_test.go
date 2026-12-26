package checkrun

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

type previewChange struct {
	File, Before, After string
	Line                int
	Create              bool
}

type previewedFinding struct {
	RuleID, File, Message, ContextualReason string
	Line, Column                            int
	Fix                                     *struct {
		Changes                                   []previewChange
		Note                                      string
		RequiresReview, RequiresExplicitSelection bool
	}
}

// previewedFindings runs `check` with the two checkers the old performance rules are reported under and returns the
// findings of one rule with the fixes the report previews.
func previewedFindings(t *testing.T, ruleID string, files map[string]string) []previewedFinding {
	t.Helper()
	if _, ok := files["package.json"]; !ok {
		files["package.json"] = `{}`
	}
	if _, ok := files["tsconfig.json"]; !ok {
		files["tsconfig.json"] = `{"compilerOptions":{"strict":true,"target":"es2022","module":"esnext","moduleResolution":"bundler"}}`
	}
	result := runMode(t, writeProject(t, files), []string{"--only", "perf,rel", "--json", "--include-contextual", "--all-findings", "--fix-selection", "all"})
	var report struct {
		Performance, Reliability struct{ Findings []previewedFinding }
	}
	if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
		t.Fatalf("%v: %s%s", err, result.Stdout, result.Stderr)
	}
	return slices.DeleteFunc(append(report.Performance.Findings, report.Reliability.Findings...), func(finding previewedFinding) bool { return finding.RuleID != ruleID })
}

// afterTexts joins the new text of every change, with the indentation of each line removed.
func afterTexts(finding previewedFinding) string {
	if finding.Fix == nil {
		return ""
	}
	var lines []string
	for _, change := range finding.Fix.Changes {
		for line := range strings.SplitSeq(change.After, "\n") {
			lines = append(lines, strings.TrimSpace(line))
		}
	}
	return strings.Join(lines, "\n")
}
