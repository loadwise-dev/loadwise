package finish

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestAHiddenRuleSetByAnyConfigLayerOrOverrideRunsAndSecretRulesAlwaysDo(t *testing.T) {
	const unproven = "array-repeated-find"
	skipped := func(configs ...string) []string {
		input := SettingsInput{}
		for _, text := range configs {
			config, err := jsv.Parse(text)
			if err != nil {
				t.Fatal(err)
			}
			input.Chain = append(input.Chain, ConfigLayer{Directory: "/project", Filename: "/project/loadwise.config.json",
				Config: config.(*jsv.Object)})
		}
		return UnrunnableHiddenRules(NewSettings(&Env{}, input).MayShowHiddenRule)
	}
	defaults := skipped(`{}`)
	if !slices.Contains(defaults, unproven) {
		t.Fatalf("%s runs by default", unproven)
	}
	for _, factual := range []string{"hardcoded-secret", "committed-secret", "dependency-known-vulnerability"} {
		if !IsRuleHiddenByDefault(factual) || slices.Contains(defaults, factual) {
			t.Errorf("%s must be hidden by default and still run", factual)
		}
	}
	for name, configs := range map[string][]string{
		"own error":     {`{"rules":{"` + unproven + `":"error"}}`},
		"own object":    {`{"rules":{"` + unproven + `":{"level":"warn"}}}`},
		"path override": {`{"overrides":[{"files":["src/**"],"rules":{"` + unproven + `":"error"}}]}`},
		"extended base": {`{"rules":{"` + unproven + `":"error"}}`, `{}`},
		"show unproven": {`{"showUnprovenRules":true}`},
	} {
		if slices.Contains(skipped(configs...), unproven) {
			t.Errorf("%s: the rule is left unrun", name)
		}
	}
	if !slices.Contains(skipped(`{"rules":{"`+unproven+`":"off"}}`), unproven) {
		t.Error("an off rule runs")
	}
}

func TestOnlyRulesWithEveryFindingHiddenAreLeftUnrun(t *testing.T) {
	skipped := UnrunnableHiddenRules(NewSettings(&Env{}, SettingsInput{}).MayShowHiddenRule)
	if len(skipped) == 0 {
		t.Fatal("no rule is left unrun")
	}
	for _, ruleID := range skipped {
		if !IsRuleHiddenByDefault(ruleID) || !slices.Contains([]string{"performance", "reliability", "security"}, rules().PillarOf(ruleID)) {
			t.Errorf("%s is left unrun", ruleID)
		}
	}
	for _, ruleID := range []string{
		"unused-import", "a11y-img-missing-alt", "migration-index-not-concurrent", "api-removed-field",
		"pg-transaction-on-pool", "pg-sequential-scan", "team-custom-rule",
	} {
		if slices.Contains(skipped, ruleID) {
			t.Errorf("%s must always run", ruleID)
		}
	}
	shown := NewSettings(&Env{}, SettingsInput{ShowUnprovenRulesVariable: "1"})
	if unrun := UnrunnableHiddenRules(shown.MayShowHiddenRule); len(unrun) != 0 {
		t.Errorf("LOADWISE_SHOW_UNPROVEN_RULES leaves %v unrun", unrun)
	}
}
