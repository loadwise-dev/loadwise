package syntaxops

import (
	"fmt"

	maintfix "github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/maint"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
)

type combineBindingsInput struct {
	RuleID string   `json:"ruleId"`
	Before string   `json:"before"`
	Afters []string `json:"afters"`
}

// combineBindings merges approved removals from one import or export list; a null answer leaves them as previewed.
func combineBindings(input combineBindingsInput) (any, error) {
	var combine func(string, []string) (string, bool)
	switch input.RuleID {
	case "unused-import":
		combine = maintfix.CombineImportRemovals
	case "unused-export":
		combine = rootunused.CombineExportRemovals
	default:
		return nil, fmt.Errorf("no binding combination for rule %q", input.RuleID)
	}
	var after *string
	if combined, ok := combine(input.Before, input.Afters); ok {
		after = &combined
	}
	return map[string]any{"after": after}, nil
}
