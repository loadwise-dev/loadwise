package finish

import (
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
