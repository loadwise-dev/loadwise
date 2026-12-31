package corerules

import (
	"slices"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const ownStyleControlReason = "The component's own stylesheet keeps this control off the page and nothing in the component shows it, so nobody meets the control itself. Check the name of the visible widget that stands for it."

// Svelte hands the element to code by a binding or an action, which the element model reads as a plain attribute.
var givesAwayElement = regexp.MustCompile(`\s(?:bind:this|use:)`)

var styledControls = []string{"input", "select", "textarea"}

// controlHiddenByOwnStylesheet is true when a plain rule of the component's own styles takes the control off the page
// and neither a rule nor a script of the component puts it back. A file picker has its own proof, which asks for the
// script that opens it.
func controlHiddenByOwnStylesheet(element *template.MarkupElement, context *RuleContext) bool {
	if !slices.Contains(styledControls, element.TagName) || template.IsStaticValue(element, "type", "file") ||
		element.HasSpreadAttributes || bindsClassOrStyle(element) || template.HasAttribute(element, "style") ||
		isHandedOn(element) || givesAwayElement.MatchString(openingTag.FindString(template.TextFrom(context.Document, element.Line, element.Column))) {
		return false
	}
	declarations := ownStyleDeclarations(context)
	if len(declarations) == 0 {
		return false
	}
	// The bare tag is a plain selector too, since the component's styles reach only its own elements.
	names := append(staticSelectorNames(element), element.TagName)
	if !plainRuleHides(element, names, declarations) {
		return false
	}
	return !slices.ContainsFunc([]string{context.Document.Text, componentClass(context)}, func(source string) bool {
		return scriptShows.MatchString(source) || scriptReveals.MatchString(source)
	})
}
