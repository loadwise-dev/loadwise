// Port of lib/accessibility/analyze.ts.
package a11ycore

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

const unitID = "O-a11y-core"

// componentElementsOf is `policy?.accessibility?.components`; nil when the policy does not carry the section. Only
// string values are kept: validateAccessibilityPolicy rejects any other value before a scan starts. Go-only helper.
func componentElementsOf(policy *rule.Policy) componentElements {
	if policy == nil {
		return nil
	}
	raw, hasAccessibility := policy.Data["accessibility"]
	if !hasAccessibility {
		return nil
	}
	var accessibility struct {
		Components map[string]any `json:"components"`
	}
	if json.Unmarshal(raw, &accessibility) != nil || accessibility.Components == nil {
		return nil
	}
	components := componentElements{}
	for name, element := range accessibility.Components {
		if text, isString := element.(string); isString {
			components[name] = text
		}
	}
	return components
}
