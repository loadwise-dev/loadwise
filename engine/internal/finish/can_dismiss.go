package finish

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/ruledata"
)

// CanDismiss reports whether a review comment may accept a finding of the rule.
func CanDismiss(ruleID string) bool {
	return !slices.Contains(ruledata.Policy().UndismissableRules, ruleID)
}
