package data

import (
	"encoding/json"
	"testing"
)

func TestEveryMaintainabilityRuleHasACompactExample(t *testing.T) {
	const fewestLines, mostLines = 2, 6
	tables := Get()
	rules := tables.Rules.Pillars["maintainability"].KnownRules
	if len(rules) < 7 {
		t.Fatalf("maintainability rules = %v", rules)
	}
	examples := tables.Examples.Maintainability
	for _, rule := range rules {
		var example struct{ Before, After []string }
		if err := json.Unmarshal(examples[rule], &example); err != nil {
			t.Errorf("%s has no example: %v", rule, err)
			continue
		}
		for _, side := range [][]string{example.Before, example.After} {
			if len(side) < fewestLines || len(side) > mostLines {
				t.Errorf("%s: example of %d lines", rule, len(side))
			}
		}
	}
	if len(examples) != len(rules) {
		t.Errorf("%d examples for %d rules", len(examples), len(rules))
	}
}
