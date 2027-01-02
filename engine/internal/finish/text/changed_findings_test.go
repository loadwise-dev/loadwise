package text

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reviewcomment"
)

func TestChangedLinesSeparateContextualFixes(t *testing.T) {
	finding := func(id string) *jsv.Object {
		fix := jsv.NewObject(jsv.Member{Key: "changes", Value: []any{jsv.NewObject()}})
		return jsv.NewObject(jsv.Member{Key: "file", Value: "a.ts"}, jsv.Member{Key: "line", Value: 1.0},
			jsv.Member{Key: "id", Value: id}, jsv.Member{Key: "ruleId", Value: "sample-rule"},
			jsv.Member{Key: "impactLevel", Value: "high"}, jsv.Member{Key: "message", Value: "Check this"},
			jsv.Member{Key: "fix", Value: fix}, jsv.Member{Key: "fixable", Value: true})
	}
	contextual := finding("cccc")
	contextual.Set("contextualReason", "Reviewed in source")
	first, second := finding("aaaa"), finding("bbbb")
	const sourceCommand = "npx loadwise fix --only perf --staged"
	for _, mixed := range []bool{false, true} {
		findings := []any{contextual}
		if mixed {
			findings = append(findings, first, second)
		}
		report := jsv.NewObject(jsv.Member{Key: "findings", Value: findings})
		source, sourceSignals := SourcePillarOutput(report, SourceOptions{Format: "text", ChangedLines: true,
			IncludeContextual: true, FixCommand: sourceCommand})
		maint, maintSignals := MaintOutput(report, MaintOptions{Format: "text", ChangedLines: true,
			Values: MaintValues{Staged: true, IncludeContextual: true}})
		check := func(output, command string, signals Signals) {
			t.Helper()
			main, review, found := strings.Cut(output, "Needs review (lower confidence): 1 finding(s)")
			if !found || strings.Contains(main, "cccc") || !strings.Contains(review, "Check this (Reviewed in source)") ||
				!strings.Contains(review, "  fix:     "+command+"cccc\n") || !strings.Contains(review, "do not affect the exit code") ||
				strings.Contains(review, "Fix all:") || strings.Contains(review, "commit again") {
				t.Errorf("unexpected review section:\n%s", output)
			}
			if signals.FindingCount != len(findings) || signals.HasAutomaticFixes != mixed {
				t.Errorf("mixed=%t: signals %+v", mixed, signals)
			}
			if !mixed && main != "" || mixed && (!strings.Contains(main, "Fix all: "+command+"aaaa,bbbb\n") ||
				!strings.Contains(main, "2 new finding(s) in changed lines. Apply fixes")) {
				t.Errorf("mixed=%t: unexpected changed-line advice:\n%s", mixed, output)
			}
		}
		check(source, sourceCommand+" --id ", sourceSignals)
		check(maint, "npx loadwise maint --staged --fix --only ", maintSignals)
	}
}

func TestChangedContextualCountsAndContractGuidance(t *testing.T) {
	report := jsv.NewObject(jsv.Member{Key: "findings", Value: []any{}}, jsv.Member{Key: "contextualFindingCount", Value: 2.0})
	source, _ := SourcePillarOutput(report, SourceOptions{Format: "text", ChangedLines: true})
	maint, _ := MaintOutput(report, MaintOptions{Format: "text", ChangedLines: true})
	for _, output := range []string{source, maint} {
		if !strings.Contains(output, HiddenFindingsLine(2.0)) || strings.Contains(output, "commit again") {
			t.Errorf("missing scoped hidden count:\n%s", output)
		}
	}
	contract := jsv.NewObject(jsv.Member{Key: "file", Value: "a.ts"}, jsv.Member{Key: "ruleId", Value: "folder-boundary"},
		jsv.Member{Key: "contextualReason", Value: "test file"})
	report = jsv.NewObject(jsv.Member{Key: "findings", Value: []any{contract}})
	maint, _ = MaintOutput(report, MaintOptions{Format: "text", ChangedLines: true, Values: MaintValues{IncludeContextual: true}})
	if !strings.Contains(maint, "Resolve the findings") || strings.Contains(maint, "Needs review") {
		t.Errorf("enforced contract moved to review:\n%s", maint)
	}
	manual := jsv.NewObject(jsv.Member{Key: "file", Value: "a.ts"}, jsv.Member{Key: "ruleId", Value: "sample-rule"})
	report.Set("findings", []any{manual, contract})
	enforced := 0
	source, _ = SourcePillarOutput(report, SourceOptions{Format: "text", ChangedLines: true,
		IncludeContextual: true, FailOn: "contract", EnforcedCount: &enforced})
	if strings.Contains(source, "commit again") || !strings.Contains(source, "1 new finding(s) in changed lines. These findings do not affect the exit code.") {
		t.Errorf("non-enforced findings should not block a commit:\n%s", source)
	}
}

func TestChangedWarningsDoNotRequireAnotherCommit(t *testing.T) {
	warning := jsv.NewObject(jsv.Member{Key: "file", Value: "a.ts"}, jsv.Member{Key: "level", Value: "warn"})
	promoted := warning.Clone()
	promoted.Set("level", "error")
	for _, findings := range [][]any{{warning}, {warning, promoted}} {
		report := jsv.NewObject(jsv.Member{Key: "findings", Value: findings})
		options := SourceOptions{Format: "text", ChangedLines: true, FailOn: "contract"}
		source, _ := SourcePillarOutput(report, options)
		security, _ := SecurityOutput(report, options)
		maint, _ := MaintOutput(report, MaintOptions{Format: "text", ChangedLines: true})
		for _, output := range []string{source, security, maint} {
			warningsOnly := len(findings) == 1
			if strings.Contains(output, "Only warnings were reported. They do not affect the exit code.") != warningsOnly ||
				strings.Contains(output, "commit again") == warningsOnly {
				t.Errorf("warningsOnly=%t: unexpected guidance:\n%s", warningsOnly, output)
			}
		}
		if strings.Contains(source, singleWarning) != (len(findings) == 2) {
			t.Errorf("mixed warning count is missing or duplicated:\n%s", source)
		}
	}
}

func TestChangedReviewPreservesCommentPlacesAndExcludesHiddenWarnings(t *testing.T) {
	warning := jsv.NewObject(jsv.Member{Key: "file", Value: "a.tsx"}, jsv.Member{Key: "level", Value: "warn"})
	contextual := warning.Clone()
	contextual.Set("contextualReason", "Already reviewed")
	enforced := warning.Clone()
	enforced.Set("level", "error")
	for _, place := range []reviewcomment.Place{reviewcomment.Children, reviewcomment.Markup} {
		for _, findings := range [][]any{{contextual}, {warning, contextual, enforced}} {
			report := jsv.NewObject(jsv.Member{Key: "findings", Value: findings})
			placeOf := func(finding *jsv.Object) reviewcomment.Place {
				if finding == contextual {
					return place
				}
				return reviewcomment.Statement
			}
			source, signals := SourcePillarOutput(report, SourceOptions{Format: "text", ChangedLines: true,
				IncludeContextual: true, ReviewPlace: placeOf})
			_, maintSignals := MaintOutput(report, MaintOptions{Format: "text", ChangedLines: true,
				Values: MaintValues{IncludeContextual: true}, ReviewPlace: placeOf})
			for _, result := range []Signals{signals, maintSignals} {
				if len(result.ReviewPlaces) != 1 || result.ReviewPlaces[0] != place {
					t.Errorf("lost contextual review syntax for %v: %+v", place, result)
				}
			}
			if strings.Contains(source, singleWarning) != (len(findings) == 3) || strings.Contains(source, "2 finding(s) are warnings") {
				t.Errorf("contextual warning counted in default section:\n%s", source)
			}
		}
	}
}

func TestChangedBulkFixHiddenDuringPreviewOrIncompleteScan(t *testing.T) {
	const command = "npx loadwise fix --only rel --staged"
	const firstID, secondID = "0123456789ab", "0123456789ab-2"
	first := jsv.NewObject(jsv.Member{Key: "file", Value: "a.ts"}, jsv.Member{Key: "id", Value: firstID},
		jsv.Member{Key: "fixable", Value: true})
	second := first.Clone()
	second.Set("id", secondID)
	report := jsv.NewObject(jsv.Member{Key: "findings", Value: []any{first, second}})
	child, _ := SourcePillarOutput(report, SourceOptions{Format: "text", ChangedLines: true, FixCommand: command})
	for _, example := range []struct {
		name                     string
		exitCode                 int
		scriptsLeftOut, filtered bool
	}{
		{"preview", 1, false, false},
		{"failed", 2, false, false},
		{"partial", 1, true, false},
		{"filtered", 1, false, true},
	} {
		t.Run(example.name, func(t *testing.T) {
			options := CheckOptions{ProjectPath: ".", Selected: []Checker{{"rel", "Reliability", "reliability"}},
				CompleteFixCoverage: true, Values: CheckValues{Staged: true}}
			if example.filtered {
				options.Values.Ignore = []string{"other-rule"}
			}
			run := checkRunWith(example.exitCode, child, 2, true)
			run.ScriptsLeftOut = example.scriptsLeftOut
			output, _ := CheckText(options, []*ChildRun{run}, example.exitCode)
			if strings.Contains(output, "Fix all: "+command+" --id "+firstID+","+secondID) != example.filtered ||
				strings.Contains(output, "Preview automatic fixes:") != (example.name == "preview") {
				t.Errorf("unexpected bulk fix guidance:\n%s", output)
			}
			for _, id := range []string{firstID, secondID} {
				if !strings.Contains(output, command+" --id "+id+"\n") {
					t.Errorf("missing individual command for %s:\n%s", id, output)
				}
			}
		})
	}
}

func TestChangedFindingsGuidanceMatchesSelectedFixes(t *testing.T) {
	manual := jsv.NewObject(jsv.Member{Key: "file", Value: "a.ts"}, jsv.Member{Key: "ruleId", Value: "sample-rule"},
		jsv.Member{Key: "id", Value: "manual"}, jsv.Member{Key: "line", Value: 1.0})
	generated := manual.Clone()
	generated.Set("id", "generated")
	generated.Set("line", 2.0)
	generated.Set("fixable", true)
	generated.Set("fix", jsv.NewObject(jsv.Member{Key: "requiresReview", Value: true}))
	for name, findings := range map[string][]any{"manual": {manual}, "mixed": {manual, generated}} {
		t.Run(name, func(t *testing.T) {
			report := jsv.NewObject(jsv.Member{Key: "findings", Value: findings})
			source, _ := SourcePillarOutput(report, SourceOptions{Format: "text", ChangedLines: true, FixCommand: "npx loadwise fix --staged"})
			maint, _ := MaintOutput(report, MaintOptions{Format: "text", ChangedLines: true, Values: MaintValues{Staged: true}})
			check := func(output, command string) {
				t.Helper()
				if name == "manual" {
					if strings.Contains(output, "  fix:") || strings.Contains(output, "Apply fixes") || !strings.Contains(output, "Resolve the findings") {
						t.Errorf("misleading manual guidance:\n%s", output)
					}
				} else if !strings.Contains(output, "  Review this fix individually before applying it.\n  fix:     "+command+"\n") ||
					!strings.Contains(output, "Resolve the findings") || strings.Contains(output, "Apply fixes") {
					t.Errorf("missing generated command or guidance:\n%s", output)
				}
			}
			check(source, "npx loadwise fix --staged --id generated")
			check(maint, "npx loadwise maint --staged --fix --only generated")
		})
	}
}
