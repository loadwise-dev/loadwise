package checkrun

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
)

func TestHiddenPoolCountPreservesUnrelatedFinding(t *testing.T) {
	const file = "transfer.ts"
	const ruleID = "pg-transaction-on-pool"
	for _, sample := range []struct {
		name, middle       string
		shared, hideCommit bool
		wantHidden         int
	}{
		{"manual", "await audit(pool);", false, false, 2},
		{"both manual", "await audit(pool);", false, true, 3},
		{"shared", "await audit();", true, false, 1},
		{"both shared", "await audit();", true, true, 2},
	} {
		t.Run(sample.name, func(t *testing.T) {
			// Passing the pool to another function prevents a shared client rewrite.
			project := writeProject(t, map[string]string{
				"package.json": "{}",
				file: "async function transfer(pool) {\n  await pool.query('BEGIN');\n  " + sample.middle +
					"\n  await pool.query('COMMIT');\n}\nconst config = JSON.parse(input);\n",
			})
			env := StandaloneEnv(project)
			registry := source.BuildersWith(env.SourceBuilderOptions())
			begin, commit := findingObj(ruleID, file, 2), findingObj(ruleID, file, 4)
			begin.Set("column", 14.0)
			commit.Set("column", 14.0)
			begin.Set("contextualReason", "Reviewed BEGIN")
			if sample.hideCommit {
				commit.Set("contextualReason", "Reviewed COMMIT")
			}
			other := findingObj("json-parse-unguarded", file, 6)
			other.Set("contextualReason", "Reviewed configuration input")
			report := jsv.NewObject()
			finish.SetFindings(report, []*jsv.Object{begin, commit, other})
			expanded := false
			attachmentCalls := 0
			env.FinishSourcePillar(finish.SourceRun{
				Settings: finish.NewSettings(env, finish.SettingsInput{}),
				Pillar:   "reliability", Result: report, IncludeContextual: &expanded,
				Output: text.SourceOptions{Format: "json"},
				AttachFixes: func(findings []*jsv.Object) string {
					// Each call resets the per-file cap. Visible repairs get first claim.
					attachmentCalls++
					if len(findings) != 2 || !slices.Contains(findings, begin) || !slices.Contains(findings, commit) {
						t.Fatal("expected both pool boundaries and no unrelated hidden finding")
					}
					if !sample.hideCommit && findings[0] != commit {
						t.Fatal("hidden BEGIN took priority over visible COMMIT")
					}
					return sitefix.AttachSource(findings, env.Loader(), registry, sitefix.Options{})
				},
			})
			if attachmentCalls != 1 {
				t.Fatalf("fix attachment calls = %d, want 1", attachmentCalls)
			}
			if (begin.Object("fix") != nil) != sample.shared || (commit.Object("fix") != nil) != sample.shared {
				t.Fatal("unexpected transaction repair availability")
			}
			if count, _ := report.Int("contextualFindingCount"); count != sample.wantHidden {
				t.Errorf("hidden findings = %d, want %d", count, sample.wantHidden)
			}
			var wantVisible []*jsv.Object
			if !sample.hideCommit {
				wantVisible = append(wantVisible, commit)
			}
			if visible := finish.Findings(report); !slices.Equal(visible, wantVisible) {
				t.Errorf("unexpected visible boundaries: %v", visible)
			}
		})
	}
}
