package finish

import (
	"math"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func TestFromRuleKeepsOrderAndUndefined(t *testing.T) {
	nested := rule.NewObject().Set("b", 1).Set("a", rule.Undefined)
	finding := rule.NewFinding("src/a.ts", 3, 7, "stray-console", "Remove <it>").
		Set("impactLevel", rule.Undefined).
		Set("related", []any{nested})
	object, err := FromRule(finding)
	if err != nil {
		t.Fatal(err)
	}
	if got := object.Keys(); len(got) != 7 || got[5] != "impactLevel" || !jsv.IsUndefined(object.Get("impactLevel")) {
		t.Errorf("keys %v, impactLevel %v", got, object.Get("impactLevel"))
	}
	if text := jsv.MustStringify(object, 0); text != `{"file":"src/a.ts","line":3,"column":7,"ruleId":"stray-console","message":"Remove <it>","related":[{"b":1}]}` {
		t.Errorf("JSON %s", text)
	}
}

func TestFromRuleNestedValuesAndPlans(t *testing.T) {
	detail := rule.NewObject().Set("end", 14).Set("absent", rule.Undefined)
	finding := rule.EmptyFinding().
		Set("raw", map[string]any{"z": 2, "a": 1}).
		Set("planMarker", rule.NewObject().Set("$undefined", true)).
		Set("details", []any{detail, nil, "text", false}).
		Set("missing", []any(nil)).
		Set("broken", "a\xffb")
	finding.SetPlan("change", detail)
	finding.SetPlan("absent", rule.Undefined)
	got, err := FromRule(finding)
	if err != nil {
		t.Fatal(err)
	}
	detail.Set("end", 99)
	const want = `{"raw":{"a":1,"z":2},"details":[{"end":14},null,"text",false],"missing":null,"broken":"a�b"}`
	if text := jsv.MustStringify(got, 0); text != want || !jsv.IsUndefined(got.Get("planMarker")) || !got.Has("planMarker") {
		t.Fatalf("unexpected finding %s", text)
	}
	plan, ok := got.GetSymbol("change")
	if !ok || plan.(*jsv.Object).Get("end") != 14.0 {
		t.Fatalf("expected detached numeric plan, got %v", plan)
	}
	if _, ok := got.GetSymbol("absent"); ok {
		t.Error("unexpected undefined plan")
	}
	finding.SetPlan("bad", math.Inf(1))
	if _, err := FromRule(finding); err == nil {
		t.Error("expected non-finite plan error")
	}
}

func TestFromRuleRejectsCyclicArray(t *testing.T) {
	items := make([]any, 1)
	items[0] = items
	if _, err := FromRule(rule.EmptyFinding().Set("details", items)); err == nil {
		t.Fatal("expected a JSON cycle error")
	}
}

func BenchmarkFromRuleWithPlan(b *testing.B) {
	finding := rule.NewFinding("src/a.ts", 3, 7, "example", "Example")
	detail := rule.NewObject().Set("start", 0).Set("end", 10)
	finding.Set("related", []any{detail}).Set("contextualReason", rule.Undefined)
	finding.SetPlan("change", detail)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := FromRule(finding); err != nil {
			b.Fatal(err)
		}
	}
}
