package corerules

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const tabDirectiveReason = "Angular Material makes this anchor a tab of a tab bar with a panel: it takes focus and answers Enter and Space, so it needs no destination."

// operatedByTabDirective: `mat-tab-link` gives an anchor the tab role, focus and Enter and Space only where its bar has
// a `tabPanel`. Without one the anchor stays a link and needs its destination. Only the active tab is in the Tab order, so
// a link that never says when it is active may be out of reach.
func operatedByTabDirective(element *template.MarkupElement, context *RuleContext) bool {
	if !template.HasAttribute(element, "mat-tab-link") && !template.HasAttribute(element, "mattablink") {
		return false
	}
	if !template.HasAttribute(element, "active") && !template.HasAttribute(element, "[active]") {
		return false
	}
	inBarWithPanel := slices.ContainsFunc(context.Ancestors, func(ancestor *template.MarkupElement) bool {
		return template.HasAttribute(ancestor, "mat-tab-nav-bar") && (template.HasAttribute(ancestor, "tabpanel") || template.HasAttribute(ancestor, "[tabpanel]"))
	})
	return inBarWithPanel && isDependency(packageManifest(context), "@angular/material")
}
