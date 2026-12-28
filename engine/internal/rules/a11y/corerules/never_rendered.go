package corerules

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const selectButtonReason = "A classic <select> renders only its options, so nobody meets this button after them. The markup is what needs fixing."

// The appearance that makes a select render all its content, in its picker.
const customizableAppearance = "base-select"

// unrenderedInSelect: a classic select renders its options only. A first-child button is how a customizable select, whose
// styles may stand elsewhere, is written.
func unrenderedInSelect(chain []*template.MarkupElement, context *RuleContext) bool {
	for index := 0; index+1 < len(chain); index++ {
		if chain[index].TagName != "select" || chain[index+1].TagName != "button" {
			continue
		}
		children := chain[index].Children
		before := children[:max(0, slices.Index(children, chain[index+1]))]
		return slices.ContainsFunc(before, func(sibling *template.MarkupElement) bool {
			return sibling.TagName == "option" || sibling.TagName == "optgroup"
		}) && !mayCustomizeSelect(context)
	}
	return false
}

func mayCustomizeSelect(context *RuleContext) bool {
	return strings.Contains(context.Document.Text, customizableAppearance) ||
		slices.ContainsFunc(pageStyles(context), func(rule styleRule) bool { return strings.Contains(rule.body, customizableAppearance) }) ||
		slices.ContainsFunc(ownStyleDeclarations(context), func(declaration styleDeclaration) bool {
			return strings.Contains(declaration.text, customizableAppearance)
		})
}
