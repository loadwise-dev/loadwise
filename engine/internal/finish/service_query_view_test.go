package finish

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func serviceListSite(t *testing.T, named bool) *jsv.Object {
	t.Helper()
	finding := rule.NewFinding("service.ts", 1, 1, "unbounded-list-query", "Inside an anonymous wrapper")
	if named {
		finding.Set("message", "Called by list()")
	}
	finding.Set("rowLimitKey", "take")
	finding.Set("contextualReason", "Service query")
	finding.SetPlan(model.ServiceQueryPlan, rule.NewObject().Set("site", []any{"findMany()", 1, 20}).Set("named", named))
	converted, err := FromRule(finding)
	if err != nil {
		t.Fatal(err)
	}
	cloned := converted.Clone()
	if serviceQueryPlan(cloned) == nil || strings.Contains(jsv.MustStringify(cloned, 0), model.ServiceQueryPlan) {
		t.Fatal("service evidence must survive cloning without entering JSON")
	}
	return cloned
}

func TestServiceQueryPresentationAfterSelection(t *testing.T) {
	for _, mode := range []string{"all", "reverse", "threshold", "hidden", "scoped", "explicit", "different fixes", "baseline", "baseline hidden", "baseline both"} {
		t.Run(mode, func(t *testing.T) {
			env := dismissalEnv(t, "service.ts", "return prisma.schedule.findMany()\n")
			anonymous := serviceListSite(t, false)
			named := serviceListSite(t, true)
			report := jsv.NewObject()
			report.Set("scannedFiles", 1.0)
			items := []*jsv.Object{named, anonymous}
			if mode == "reverse" {
				slices.Reverse(items)
			}
			SetFindings(report, items)
			include := mode != "hidden" && mode != "scoped" && mode != "threshold" && mode != "baseline hidden"
			run := SourceRun{
				Pillar: "performance", Result: report, IncludeContextual: &include,
				Settings:            NewSettings(env, SettingsInput{}),
				Output:              text.SourceOptions{Format: "json", IncludeContextual: include},
				PreserveSelectedIDs: mode == "explicit",
				AttachFixes: func(findings []*jsv.Object) string {
					for _, finding := range findings {
						fix := jsv.NewObject()
						fix.Set("requiresReview", true)
						edit := jsv.NewObject()
						edit.Set("after", "take: 100")
						if mode == "different fixes" && finding == anonymous {
							edit.Set("after", "take: 50")
						}
						fix.Set("changes", []any{edit})
						finding.Set("fix", fix)
					}
					return ""
				},
			}
			want := []*jsv.Object{named}
			switch mode {
			case "explicit", "different fixes":
				want = []*jsv.Object{named, anonymous}
			case "threshold":
				want = nil
				run.MinImpact = "high"
				low := dismissalSite("service.ts", "unknown", 1)
				low.Set("contextualReason", "separate note")
				low.Set("impactLevel", "low")
				SetFindings(report, append(items, low))
			case "hidden":
				want = nil
			case "scoped":
				want = nil
				run.FilterFindings = func(findings []*jsv.Object) []*jsv.Object {
					return slices.DeleteFunc(findings, func(finding *jsv.Object) bool { return finding == named })
				}
			case "baseline", "baseline hidden", "baseline both":
				want = nil
				if mode == "baseline" {
					want = []*jsv.Object{anonymous}
				}
				run.Baseline = func(_ *jsv.Object, findings []*jsv.Object) BaselineResult {
					if !include {
						if len(findings) != 0 {
							t.Fatal("default baseline saw contextual findings")
						}
						return BaselineResult{Note: &text.Baseline{}}
					}
					if len(findings) != 2 {
						t.Fatal("baseline lost a query occurrence")
					}
					if mode == "baseline both" {
						return BaselineResult{Note: &text.Baseline{Hidden: 2}}
					}
					return BaselineResult{Findings: findings[1:], Note: &text.Baseline{Hidden: 1}}
				}
			}
			outcome := env.FinishSourcePillar(run)
			if !slices.Equal(Findings(report), want) || items[0].Str("id") == "" || items[1].Str("id") != items[0].Str("id")+"-2" {
				t.Fatalf("unexpected queries or IDs: %s", outcome.Stdout)
			}
			if report.Get("contextualFindingCount") != float64(max(1, len(want))) {
				t.Fatalf("wrong scoped count: %s", outcome.Stdout)
			}
		})
	}
}

func TestServiceQueryDistinctEvidence(t *testing.T) {
	named := serviceListSite(t, true)
	anonymous := serviceListSite(t, false)
	named.Set("id", "original")
	anonymous.Set("id", "other")
	unmarked := []*jsv.Object{named.Clone(), anonymous.Clone()}
	for _, item := range unmarked {
		item.SetSymbol(model.ServiceQueryPlan, nil)
	}
	if len(uniquePerformanceReports(unmarked, true)) != 2 {
		t.Fatal("unmarked reports must retain both IDs")
	}
	if got := uniqueServiceQueries([]*jsv.Object{named, anonymous}); !slices.Equal(got, []*jsv.Object{named}) {
		t.Fatal("grouping depended on an occurrence suffix")
	}
	for field, value := range map[string]any{
		"file": "other.ts", "column": 7.0, "line": 2.0, "rowLimitKey": "limit",
		"level": "error", "contextualReason": "Reviewed separately", "confidence": "confirmed",
		"hotPath": jsv.NewObject(), "dismissalOccurrence": "2/2",
	} {
		distinct := anonymous.Clone()
		distinct.Set(field, value)
		if got := uniqueServiceQueries([]*jsv.Object{named, distinct}); len(got) != 2 {
			t.Errorf("lost distinct %s", field)
		}
	}
	for _, mode := range []string{"direct", "two named", "different span", "different operation"} {
		distinct := anonymous.Clone()
		switch mode {
		case "direct":
			distinct.SetSymbol(model.ServiceQueryPlan, nil)
		case "two named":
			distinct = serviceListSite(t, true)
			distinct.Set("message", "Called by other()")
		case "different span", "different operation":
			plan := serviceQueryPlan(distinct).Clone()
			site := []any{"findMany()", 1.0, 21.0}
			if mode == "different operation" {
				site = []any{"find()", 1.0, 20.0}
			}
			plan.Set("site", site)
			distinct.SetSymbol(model.ServiceQueryPlan, plan)
		}
		if got := uniqueServiceQueries([]*jsv.Object{named, distinct}); len(got) != 2 {
			t.Errorf("lost distinct report: %s", mode)
		}
	}
}
