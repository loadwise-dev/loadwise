package checkrun

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
)

func TestHiddenPoolEditsRespectPerFileLimit(t *testing.T) {
	const file = "reviewed.ts"
	const ruleID = "pg-transaction-on-pool"
	env := StandaloneEnv(t.TempDir())
	expanded := false
	for _, size := range []int{1, sitefix.MaxFixesPerFile, sitefix.MaxFixesPerFile + 1} {
		report := jsv.NewObject()
		var hidden []*jsv.Object
		for i := 0; i < size; i++ {
			boundary := findingObj(ruleID, file, float64(i+1))
			boundary.Set("contextualReason", "Already reviewed")
			hidden = append(hidden, boundary)
		}
		finish.SetFindings(report, hidden)
		attempts := 0
		outcome := env.FinishSourcePillar(finish.SourceRun{
			Settings: finish.NewSettings(env, finish.SettingsInput{}),
			Pillar:   "reliability", Result: report, IncludeContextual: &expanded,
			Output: text.SourceOptions{Format: "json"},
			AttachFixes: func(items []*jsv.Object) string {
				attempts += len(items)
				if attempts > sitefix.MaxFixesPerFile {
					return sitefix.LimitNote(file)
				}
				return ""
			},
		})
		want := 0
		if size == sitefix.MaxFixesPerFile {
			want = size
		}
		count, _ := report.Int("contextualFindingCount")
		if attempts != want || outcome.Stderr != "" || count != size || len(finish.Findings(report)) != 0 {
			t.Errorf("%d hidden sites: %d attempts, %d hidden, stderr=%q", size, attempts, count, outcome.Stderr)
		}
	}
}

func TestPoolTransactionReviewKeepsActiveBoundary(t *testing.T) {
	const file = "transfer.ts"
	const ruleID = "pg-transaction-on-pool"
	const beginText = "  await pool.query('BEGIN');"
	const commitText = "  await pool.query('COMMIT');"
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "package.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, file), []byte("async function transfer(pool) {\n"+beginText+"\n"+commitText+"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	realProject, ok := realpath(project)
	if !ok {
		t.Fatal("cannot resolve project directory")
	}
	boundary := func(line float64) *jsv.Object {
		finding := findingObj(ruleID, file, line)
		finding.Set("column", 14.0)
		return finding
	}
	original := []*jsv.Object{boundary(2), boundary(3)}
	StandaloneEnv(project).AssignSourceIDs(original, project)
	review := func(finding *jsv.Object, statement string) reviewOutcome {
		line, _ := finding.Int("line")
		return reviewOutcome{ID: finding.Str("id"), Checker: "rel", RuleID: ruleID, RootFile: file, Line: &line,
			LineHash: hashVerdictLine(statement), Status: "intentional", Evidence: "Reviewed the transaction boundary"}
	}
	for _, sample := range []struct {
		name, scope                         string
		expanded, both, preserve            bool
		wantCount, wantContextual, wantCode int
	}{
		{"default", "", false, false, false, 1, 0, 1},
		{"expanded", "", true, false, false, 1, 0, 1},
		{"both contextual", "", true, true, false, 1, 1, 0},
		{"both hidden", "", false, true, false, 0, 1, 0},
		{"commit only", "changed", false, false, false, 1, 0, 1},
		{"reviewed commit only", "changed", false, true, false, 0, 1, 0},
		{"expanded reviewed commit only", "changed", true, true, false, 1, 1, 0},
		{"explicit IDs", "", true, false, true, 2, 1, 1},
		{"baselined BEGIN and active COMMIT", "baseline", true, false, false, 1, 1, 1},
		{"baselined BEGIN and reviewed COMMIT", "baseline", true, true, false, 1, 2, 0},
	} {
		t.Run(sample.name, func(t *testing.T) {
			state := t.TempDir()
			store := makeHistoryStore(t, state, realProject, "")
			reviews := []reviewOutcome{review(original[0], beginText)}
			if sample.both {
				reviews = append(reviews, review(original[1], commitText))
			}
			writeReviewFile(t, store, "1700000000001-00000000000000000001-00000000-0000-0000-0000-000000000001.review.json", reviews)
			env, _ := CommandEnv(project, testStateEnv(state))
			registry := source.BuildersWith(env.SourceBuilderOptions())
			begin, commit := boundary(2), boundary(3)
			report := jsv.NewObject()
			finish.SetFindings(report, []*jsv.Object{begin, commit})
			var changed func([]*jsv.Object) []*jsv.Object
			var baseline finish.ApplyBaseline
			switch sample.scope {
			case "changed":
				changed = func(items []*jsv.Object) []*jsv.Object {
					for _, item := range items {
						if item == commit {
							return []*jsv.Object{item}
						}
					}
					return nil
				}
			case "baseline":
				baseline = func(_ *jsv.Object, items []*jsv.Object) finish.BaselineResult {
					if len(items) != 2 || items[0] != begin || items[1] != commit {
						t.Fatal("expected both boundaries before baseline matching")
					}
					return finish.BaselineResult{Findings: items[1:], Note: &text.Baseline{Hidden: 1}}
				}
			}
			outcome := env.FinishSourcePillar(finish.SourceRun{
				FilterFindings: changed, ChangedLines: changed != nil, Baseline: baseline,
				Settings: finish.NewSettings(env, finish.SettingsInput{}),
				Pillar:   "reliability", Result: report, IncludeContextual: &sample.expanded,
				PreserveSelectedIDs: sample.preserve,
				Output:              text.SourceOptions{Format: "json", IncludeContextual: sample.expanded},
				AttachFixes: func(findings []*jsv.Object) string {
					return sitefix.AttachSource(findings, env.Loader(), registry, sitefix.Options{})
				},
			})
			if begin.Str("contextualReason") == "" || (commit.Str("contextualReason") != "") != sample.both {
				t.Fatal("saved reviews did not match the expected boundaries")
			}
			got := finish.Findings(report)
			count, _ := report.Int("contextualFindingCount")
			if outcome.Code != sample.wantCode || len(got) != sample.wantCount || count != sample.wantContextual {
				t.Fatalf("exit=%d findings=%d contextual=%d", outcome.Code, len(got), count)
			}
			want := commit
			if sample.scope == "" && (sample.both || sample.preserve) {
				want = begin
			}
			if baseline != nil && report.Get("baselineHidden") != float64(1) {
				t.Fatal("expected the baseline to hide only BEGIN")
			}
			if len(got) != 0 && (got[0] != want || want.Object("fix") == nil || want.Str("id") == "") {
				t.Fatal("lost selected boundary or generated repair")
			}
			if begin.Str("id") != original[0].Str("id") || commit.Str("id") != original[1].Str("id") {
				t.Fatal("selection changed the transaction boundary IDs")
			}
		})
	}
}
