package checkrun

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/changes"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

func scopedFinding(id, target, before string) *jsv.Object {
	change := jsv.NewObject(jsv.Member{Key: "file", Value: target}, jsv.Member{Key: "line", Value: 8.0},
		jsv.Member{Key: "before", Value: before}, jsv.Member{Key: "after", Value: "replacement"})
	fix := jsv.NewObject(jsv.Member{Key: "changes", Value: []any{change}})
	return jsv.NewObject(jsv.Member{Key: "id", Value: id}, jsv.Member{Key: "file", Value: "app.ts"},
		jsv.Member{Key: "line", Value: 8.0}, jsv.Member{Key: "fixable", Value: true}, jsv.Member{Key: "fix", Value: fix})
}

func TestChangedFixGuidanceNeedsFixesForEveryError(t *testing.T) {
	inScope := scopedFinding("aa", "app.ts", "first")
	outside := scopedFinding("bb", "app.ts", "starts here\nends elsewhere")
	report := jsv.NewObject(jsv.Member{Key: "findings", Value: []any{inScope, outside}})
	check := func(file string, first, last int) (bool, bool) {
		return first == 8 && last == 8, file == "app.ts"
	}
	for _, outsideIsError := range []bool{true, false} {
		inScope.Set("level", "warn")
		outside.Set("level", "error")
		if !outsideIsError {
			inScope.Set("level", "error")
			outside.Set("level", "warn")
		}
		source, _ := text.SourcePillarOutput(report, text.SourceOptions{Format: "text", ChangedLines: true,
			FixCommand: "fix --staged", CheckChangedLines: check})
		maint, _ := text.MaintOutput(report, text.MaintOptions{Format: "text", ChangedLines: true,
			Values: text.MaintValues{Staged: true}, CheckChangedLines: check})
		for _, output := range []string{source, maint} {
			if strings.Count(output, "  fix:") != 1 || strings.Contains(output, "Resolve the findings") != outsideIsError ||
				strings.Contains(output, "Apply fixes") == outsideIsError {
				t.Errorf("outsideIsError=%t: output:\n%s", outsideIsError, output)
			}
		}
	}
}

func TestChangedFixGuidanceKeepsOnlyConfirmedEditsInBulk(t *testing.T) {
	report := jsv.NewObject(jsv.Member{Key: "findings", Value: []any{
		scopedFinding("aa", "app.ts", "first"), scopedFinding("bb", "app.ts", "second"),
		scopedFinding("cc", "app.ts", "starts here\nends elsewhere"), scopedFinding("dd", "other.ts", "unknown"),
	}})
	check := func(file string, first, last int) (bool, bool) {
		return first == 8 && last == 8, file == "app.ts"
	}
	output, signals := text.SourcePillarOutput(report, text.SourceOptions{Format: "text", ChangedLines: true,
		FixCommand: "fix --staged", CheckChangedLines: check})
	if signals.FindingCount != 4 || !signals.HasAutomaticFixes || !strings.Contains(output, "Fix all: fix --staged --id aa,bb\n") ||
		strings.Contains(output, "--id cc") || !strings.Contains(output, "--id dd") || !strings.Contains(output, "could not verify") {
		t.Errorf("signals %+v, output:\n%s", signals, output)
	}
}

func TestChangedFixGuidanceChecksEveryOriginalLine(t *testing.T) {
	const filename = "apps/web/transfer.ts"
	const since = "HEAD"
	for _, command := range []string{relCommand, maintCommand} {
		for _, full := range []bool{false, true} {
			t.Run(command, func(t *testing.T) {
				ranges := []changes.LineRange{{Start: 8, End: 8}}
				if full {
					ranges[0].Start = 5
				}
				scope := &plan.ChangedScope{}
				ctx := &Context{Env: &finish.Env{Cwd: "/repo", Path: nodepath.Posix}, Plan: &plan.Plan{ChangedLines: scope}}
				scope.Source = map[string][]changes.LineRange{system.FileKey(ctx.Env.Resolve(filename)): ranges}
				scope.Maint.Ranges = map[string][]changes.LineRange{filename: ranges}
				check := ctx.changedFixLines(command)
				hunk := func(line float64, before string) *jsv.Object {
					return jsv.NewObject(jsv.Member{Key: "file", Value: filename}, jsv.Member{Key: "line", Value: line},
						jsv.Member{Key: "before", Value: before}, jsv.Member{Key: "after", Value: "replacement"})
				}
				ruleID := "pg-transaction-on-pool"
				edits := []any{hunk(5, "BEGIN\r\ndebit\r\ncredit\r\nCOMMIT")}
				if command == maintCommand {
					ruleID = "unused-import"
					edits = []any{hunk(8, "import { unused }"), hunk(5, "import { other }")}
				}
				fix := jsv.NewObject(jsv.Member{Key: "changes", Value: edits})
				finding := jsv.NewObject(jsv.Member{Key: "id", Value: "abcd"}, jsv.Member{Key: "file", Value: filename},
					jsv.Member{Key: "ruleId", Value: ruleID}, jsv.Member{Key: "line", Value: 8.0},
					jsv.Member{Key: "message", Value: "Check this"}, jsv.Member{Key: "fixable", Value: true}, jsv.Member{Key: "fix", Value: fix})
				report := jsv.NewObject(jsv.Member{Key: "findings", Value: []any{finding}})
				original := jsv.MustStringify(report, 0)
				var output, expected string
				var signals text.Signals
				if command == maintCommand {
					ref := since
					output, signals = text.MaintOutput(report, text.MaintOptions{Format: "text", ChangedLines: true,
						Values: text.MaintValues{ChangedSince: &ref, Workspace: []string{"web"}}, CheckChangedLines: check})
					expected = "npx loadwise maint --workspace web --changed-since HEAD --fix --only abcd"
				} else {
					prefix := ctx.changedFixCommand(command, ".", sourceValues{staged: true, workspace: []string{"web"}})
					output, signals = text.SourcePillarOutput(report, text.SourceOptions{Format: "text", ChangedLines: true,
						FixCommand: prefix, CheckChangedLines: check})
					expected = "npx loadwise fix --only rel --workspace web --staged --id abcd"
				}
				if signals.FindingCount != 1 || signals.HasAutomaticFixes != full || !strings.Contains(output, "#abcd") ||
					strings.Contains(output, expected) != full || strings.Contains(output, "Apply fixes") != full ||
					strings.Contains(output, "extends beyond the selected lines") == full || jsv.MustStringify(report, 0) != original {
					t.Errorf("full=%t: signals %+v, output:\n%s", full, signals, output)
				}
			})
		}
	}
}
