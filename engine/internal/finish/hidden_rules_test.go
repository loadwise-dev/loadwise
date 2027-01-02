package finish

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	ruleproof "github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func TestAHiddenRuleSetByAnyConfigLayerOrOverrideRunsAndSecretRulesAlwaysDo(t *testing.T) {
	// Use a rule with no per-finding confirmation path. Partially visible
	// rules must run even when the configuration does not mention them.
	const unproven = "array-shift-in-fifo-drain"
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

func TestHiddenRulesRequireTheirOwnProof(t *testing.T) {
	skipped := UnrunnableHiddenRules(NewSettings(&Env{}, SettingsInput{}).MayShowHiddenRule)
	for ruleID, reason := range ruleproof.ShownWhenConfirmed {
		if !IsRuleHiddenByDefault(ruleID) || slices.Contains(skipped, ruleID) {
			t.Errorf("%s must run to check individual findings", ruleID)
		}
		finding := jsv.NewObject()
		finding.Set("ruleId", ruleID)
		finding.Set("confidence", "confirmed")
		finding.Set("confidenceReason", reason)
		if reason == "" || !isFactualConfirmation(finding) {
			t.Errorf("%s failed to recognize its evidence", ruleID)
		}
		finding.Set("confidenceReason", "other")
		if isFactualConfirmation(finding) {
			t.Errorf("%s accepted a different confirmation", ruleID)
		}
	}
}

func TestOnlyMatchingAdditionalProofIsVisible(t *testing.T) {
	for ruleID, reason := range ruleproof.AdditionalConfirmation {
		if ruleproof.ShownWhenConfirmed[ruleID] == "" || reason == "" || reason == ruleproof.ShownWhenConfirmed[ruleID] {
			t.Fatalf("%s needs distinct evidence for both proofs", ruleID)
		}
		finding := jsv.NewObject()
		finding.Set("ruleId", ruleID)
		finding.Set("confidenceReason", reason)
		if isFactualConfirmation(finding) {
			t.Fatal("a sentence without confirmation must stay hidden")
		}
		finding.Set("confidence", "confirmed")
		if !isFactualConfirmation(finding) {
			t.Errorf("%s did not recognize its second proof", ruleID)
		}
		for other := range ruleproof.ShownWhenConfirmed {
			if other == ruleID {
				continue
			}
			finding.Set("ruleId", other)
			if isFactualConfirmation(finding) {
				t.Fatalf("%s accepted evidence for %s", other, ruleID)
			}
		}
	}
}

func TestAConfirmedStreamCrashShowsAndOtherFindingsOfItsRuleStayHidden(t *testing.T) {
	const ruleID = "stream-pipe-unhandled-error"
	if !IsRuleHiddenByDefault(ruleID) {
		t.Fatalf("%s is not hidden by default", ruleID)
	}
	if slices.Contains(UnrunnableHiddenRules(NewSettings(&Env{}, SettingsInput{}).MayShowHiddenRule), ruleID) {
		t.Errorf("%s is left unrun, so its confirmed findings cannot show", ruleID)
	}
	for _, test := range []struct {
		name, ruleID, confidence, evidence string
		shown                              bool
	}{
		{"proven crash", ruleID, "confirmed", ruleproof.ServerCrash, true},
		{"cursor crash", ruleID, "confirmed", ruleproof.CursorStreamCrash, true},
		{"no proof", ruleID, "", "", false},
		{"likely", ruleID, "likely", ruleproof.ServerCrash, false},
		{"other evidence", ruleID, "confirmed", "Another reason.", false},
		{"other rule", "http-call-without-timeout", "confirmed", ruleproof.ServerCrash, false},
	} {
		finding := jsv.NewObject()
		finding.Set("ruleId", test.ruleID)
		if test.confidence != "" {
			finding.Set("confidence", test.confidence)
			finding.Set("confidenceReason", test.evidence)
		}
		if shown := DefaultHidingReason(finding) == ""; shown != test.shown {
			t.Errorf("%s: shown = %t, want %t", test.name, shown, test.shown)
		}
	}
}
