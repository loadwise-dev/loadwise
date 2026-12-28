package corerules

import "github.com/loadwise-dev/loadwise/engine/internal/shared/template"

// autocompleteElsewhereReason covers fields whose purpose is decided outside their own markup.
func autocompleteElsewhereReason(element *template.MarkupElement, context *RuleContext) string {
	if forwardsCallerAttributes(element, context) {
		return "Vue passes the caller's attributes to this component's only root element, so callers can set autocomplete. Check where the component is used."
	}
	return storedRecordReason(element, context)
}
