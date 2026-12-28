package jsv

import "testing"

func TestClonesPreservePlanSymbols(t *testing.T) {
	plan := NewObject(Member{Key: "line", Value: 2.0})
	finding := NewObject(Member{Key: "ruleId", Value: "throw-string"})
	finding.SetSymbol("plan", plan)
	shallow := finding.Clone()
	if value, ok := shallow.GetSymbol("plan"); !ok || value != plan {
		t.Error("shallow clone lost the shared plan value")
	}
	shallow.SetSymbol("plan", nil)
	if value, _ := finding.GetSymbol("plan"); value != plan {
		t.Error("shallow clone shared the symbol map")
	}

	deep := Clone(finding).(*Object)
	value, ok := deep.GetSymbol("plan")
	if !ok || value == plan || MustStringify(value, 0) != `{"line":2}` {
		t.Fatalf("expected independent copy of the plan, got %v", value)
	}
	if text := MustStringify(deep, 0); text != `{"ruleId":"throw-string"}` {
		t.Fatalf("serialized symbols in %s", text)
	}
}
