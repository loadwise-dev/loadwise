package lwconfig

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/relevidence"
)

func TestDefaultCheckRunsHiddenRulesWithConfirmedFindings(t *testing.T) {
	options, err := ParseCheckArgs([]string{"--json"}, t.TempDir(), func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	skipped := SkipRules(options.Settings, options, func(string) string { return "" })
	for ruleID := range relevidence.ShownWhenConfirmed {
		if !isRuleHiddenByDefault(ruleID) || slices.Contains(skipped, ruleID) {
			t.Errorf("%s must be hidden by default and still run", ruleID)
		}
	}
	if !slices.Contains(skipped, "http-call-without-timeout") {
		t.Error("a hidden rule without such findings runs")
	}
}
