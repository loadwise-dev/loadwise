package finish

// What `loadwise fix` asks about a finding before it applies its fix (internal/fix).

import "slices"

// TestWriteClassifier says why a write rule's finding in a test source is doubtful, "" when it is not.
func (e *Env) TestWriteClassifier() func(file, ruleID string) string { return e.testWriteClassifier() }

// IsMaintainabilityContract is true for a rule whose findings a default maintainability scan lists even when they are
// contextual.
func IsMaintainabilityContract(ruleID string) bool {
	return slices.Contains(rules().Pillars["maintainability"].ContractRules, ruleID)
}
