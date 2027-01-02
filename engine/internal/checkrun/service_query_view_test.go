package checkrun

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

type serviceQuerySource string

func (source serviceQuerySource) Read(string) (string, bool) { return string(source), true }
func (serviceQuerySource) Tree(string) *ast.SourceFile       { return nil }

func TestServiceQueryPresentationPreservesReviewsAndBaseline(t *testing.T) {
	const statement = "return prisma.schedule.findMany()"
	const source = "function first() {\n" + statement + "\n}\nfunction second() {\n" + statement + "\n}\n"
	const ruleID = "unbounded-list-query"
	root := t.TempDir()
	env := &finish.Env{Cwd: root, Path: testFlavor(), Sources: serviceQuerySource(source)}
	makeSite := func(line float64, caller string, named bool) *jsv.Object {
		finding := findingObj(ruleID, "service.ts", line)
		finding.Set("column", 24.0)
		finding.Set("rowLimitKey", "take")
		finding.Set("contextualReason", "service result")
		finding.Set("message", caller)
		plan := jsv.NewObject()
		plan.Set("named", named)
		plan.Set("site", []any{"findMany()", line, line + 1})
		finding.SetSymbol(model.ServiceQueryPlan, plan)
		return finding
	}
	run := func(baseline finish.ApplyBaseline, items ...*jsv.Object) []*jsv.Object {
		include := true
		report := jsv.NewObject()
		report.Set("scannedFiles", 1.0)
		finish.SetFindings(report, items)
		env.FinishSourcePillar(finish.SourceRun{
			Pillar: "performance", Result: report, IncludeContextual: &include, Baseline: baseline,
			Settings: finish.NewSettings(env, finish.SettingsInput{}),
			Output:   text.SourceOptions{Format: "json", IncludeContextual: include},
		})
		if baseline != nil && (report.Get("contextualFindingCount") != 2.0 || report.Get("baselineHidden") != 2.0) {
			t.Fatal("expected two contextual sites, with both witnesses at the original site consumed")
		}
		return finish.Findings(report)
	}

	anonymous := makeSite(2, "request", false)
	named := makeSite(2, "list()", true)
	env.AssignSourceIDs([]*jsv.Object{anonymous, named}, root)
	secondID := named.Str("id")
	if secondID != anonymous.Str("id")+"-2" {
		t.Fatal("expected a repeated source ID")
	}
	for name, contents := range map[string]string{"service.ts": source, "package.json": "{}"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	state := t.TempDir()
	realRoot, _ := realpath(root)
	store := makeHistoryStore(t, state, realRoot, "")
	line, column := 2, 24
	writeReviewFile(t, store, "1700000000001-00000000000000000001-00000000-0000-0000-0000-000000000001.review.json", []reviewOutcome{{
		ID: secondID, RuleID: ruleID, RootFile: "service.ts", Line: &line, Column: &column,
		LineHash: hashVerdictLine(statement), Status: "intentional", Evidence: "reviewed named caller",
	}})
	guard := newVerdictGuard(testStateEnv(state), testFlavor())
	var consulted []*jsv.Object
	env.Remembered = func(base string, findings ...*jsv.Object) func(*jsv.Object) string {
		remember := guard.remembered(base, findings...)
		return func(finding *jsv.Object) string {
			consulted = append(consulted, finding)
			return remember(finding)
		}
	}
	got := run(nil, anonymous, named)
	if !slices.Equal(got, []*jsv.Object{named}) || named.Str("id") != secondID || named.Str("contextualReason") != "service result" || len(consulted) != 0 {
		t.Fatal("already-contextual reports should retain the named ID and existing reason without a verdict lookup")
	}
	first := makeSite(2, "request", false)
	second := makeSite(2, "list()", true)
	first.Delete("contextualReason")
	second.Delete("contextualReason")
	got = run(nil, first, second)
	if !slices.Equal(consulted, []*jsv.Object{first, second}) || len(got) != 2 ||
		second.Str("id") != secondID || second.Str("contextualReason") != verdictReasonPrefix+"reviewed named caller" ||
		first.Str("contextualReason") == second.Str("contextualReason") {
		t.Fatal("settings must apply the remembered verdict only to the original second occurrence and keep both reasons")
	}
	env.Remembered = nil

	keys := func(items []*jsv.Object) []findingKey {
		var result []findingKey
		for _, fingerprint := range env.FindingBaseIDs(items, root, nil) {
			result = append(result, findingKey{key: baselineKey{ruleID: ruleID, file: "service.ts", fingerprint: fingerprint}})
		}
		return result
	}
	original := []*jsv.Object{makeSite(2, "request", false), makeSite(2, "list()", true)}
	document := updatedBaseline(nil, "performance", keys(original), nil)
	baseline := func(_ *jsv.Object, items []*jsv.Object) finish.BaselineResult {
		fresh, _ := matchBaseline(document, "performance", items, keys(items))
		return finish.BaselineResult{Findings: fresh, Note: &text.Baseline{Hidden: len(items) - len(fresh)}}
	}
	added := makeSite(5, "other()", true)
	if current := run(baseline, original[0], original[1], added); !slices.Equal(current, []*jsv.Object{added}) {
		t.Fatal("recorded count of two consumed a new identical statement")
	}
}
