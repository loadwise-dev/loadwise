package finish

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	ruleproof "github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func rules() *data.Rules { return &data.Get().Rules }

// IsRuleHiddenByDefault is review-first-rules isRuleHiddenByDefault, evaluated for every registered id at build time.
func IsRuleHiddenByDefault(ruleID string) bool {
	tables := rules()
	if slices.Contains(tables.ReviewFirstRules, ruleID) {
		return true
	}
	return tables.ByRule[ruleID].HiddenByDefault
}

// IsDefaultHidingReason is isDefaultHidingReason: the reason is one the default visibility policy assigns.
func IsDefaultHidingReason(reason jsv.Value) bool {
	tables := rules()
	return reason == tables.ReviewFirstReason || reason == tables.UnprovenRuleReason
}

// isFactualConfirmation is isFactualConfirmation: a confirmation that shows a hidden rule.
func isFactualConfirmation(finding *jsv.Object) bool {
	if finding.Get("confidence") != "confirmed" {
		return false
	}
	tables := rules()
	ruleID := finding.Str("ruleId")
	if ruleID == tables.DependencyRule {
		return true
	}
	reason := finding.Get("confidenceReason")
	if ruleproof.ShownWhenConfirmed[ruleID] != "" {
		return ruleproof.Matches(ruleID, finding.Str("confidenceReason"))
	}
	return slices.Contains(tables.SecretRules, ruleID) &&
		(reason == tables.ProviderTokenEvidence || reason == tables.CompletePrivateKeyEvidence)
}

// DefaultHidingReason is defaultHidingReason: the reason that hides the finding by default, "" when it shows.
func DefaultHidingReason(finding *jsv.Object) string {
	ruleID := finding.Str("ruleId")
	if !IsRuleHiddenByDefault(ruleID) || isFactualConfirmation(finding) {
		return ""
	}
	tables := rules()
	if slices.Contains(tables.ReviewFirstRules, ruleID) {
		return tables.ReviewFirstReason
	}
	return tables.UnprovenRuleReason
}

// WithdrawConfirmation is confidence withdrawConfirmation: a contextual reason other than default hiding outranks the
// rule's confirmation.
func WithdrawConfirmation(finding *jsv.Object) {
	if finding.Get("confidence") != "confirmed" || IsDefaultHidingReason(finding.Get("contextualReason")) {
		return
	}
	finding.Delete("confidence")
	finding.Delete("confidenceReason")
}

// UnrunnableHiddenRules is unrunnableHiddenRules: the rules a default report can leave unrun, in configured order.
func UnrunnableHiddenRules(mayShowHiddenRule func(string) bool) []string {
	tables := rules()
	var unrunnable []string
	for _, ruleID := range tables.ConfiguredRuleIDs {
		pillar := tables.PillarOf(ruleID)
		if pillar == "" || !slices.Contains(tables.StrictPillars, pillar) || !IsRuleHiddenByDefault(ruleID) ||
			slices.Contains(tables.SecretRules, ruleID) || ruleID == tables.DependencyRule ||
			ruleproof.ShownWhenConfirmed[ruleID] != "" || mayShowHiddenRule(ruleID) {
			continue
		}
		unrunnable = append(unrunnable, ruleID)
	}
	return unrunnable
}

// SkippedRules is the set skipped-rules selectSkippedRules chooses: none unless enabled (the parent's internal
// --skip-hidden-rules flag).
type SkippedRules map[string]bool

// SelectSkippedRules is selectSkippedRules.
func SelectSkippedRules(enabled bool, mayShowHiddenRule func(string) bool) SkippedRules {
	skipped := SkippedRules{}
	if enabled {
		for _, ruleID := range UnrunnableHiddenRules(mayShowHiddenRule) {
			skipped[ruleID] = true
		}
	}
	return skipped
}

// Drop is dropSkippedRules: it drops the findings of the rules this run leaves unrun and marks the pillar's report when
// it left any of its rules unrun. report holds `findings`.
func (s SkippedRules) Drop(report *jsv.Object, pillar string) {
	if len(s) == 0 {
		return
	}
	findings := objects(report.Get("findings"))
	kept := make([]any, 0, len(findings))
	for _, finding := range findings {
		if !s[finding.Str("ruleId")] {
			kept = append(kept, finding)
		}
	}
	report.Set("findings", kept)
	for ruleID := range s {
		if rules().PillarOf(ruleID) == pillar {
			report.Set("skippedUnprovenRules", true)
			return
		}
	}
}

// objects is the objects of a findings array.
func objects(value jsv.Value) []*jsv.Object {
	switch items := value.(type) {
	case []*jsv.Object:
		return items
	case []any:
		result := make([]*jsv.Object, 0, len(items))
		for _, item := range items {
			if object, ok := item.(*jsv.Object); ok {
				result = append(result, object)
			}
		}
		return result
	}
	return nil
}
