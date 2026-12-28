package corerules

import (
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocus"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const namedButtonImageReason = "The button around this image has an aria-label, which is all that screen readers say for the button and what it holds. Check that the label also says what the image shows."

// A label that can be missing leaves the button to be named by what it holds, the image included.
var uncertainLabel = regexp.MustCompile("&&|\\?\\.|\\b(?:undefined|null|false)\\b|(?:''|\"\"|``)")

// isInsideNamedButton: the content of a button is presentational, so an image in it is not read on its own, and a label
// takes the place of the content in the button's name.
func isInsideNamedButton(image *template.MarkupElement, context *RuleContext) bool {
	if image.TagName != "img" {
		return false
	}
	button := lastIndexFunc(context.Ancestors, isButton)
	if button < 0 || holdsTabStop(context.Ancestors, button+1, image) {
		return false
	}
	holder := context.Ancestors[button]
	label := template.AttributeNamed(holder, "aria-label")
	return label != nil && !holder.HasSpreadAttributes && template.MaySupplyName(holder, "aria-label") &&
		(label.Value.Kind == template.MarkupValueStatic || !uncertainLabel.MatchString(template.WrittenValue(context.Document, label)))
}

// holdsTabStop: a link or another control inside a button is still reached and read on its own, with the image as its name.
func holdsTabStop(ancestors []*template.MarkupElement, inside int, image *template.MarkupElement) bool {
	return slices.ContainsFunc(append(slices.Clone(ancestors[inside:]), image), func(element *template.MarkupElement) bool {
		return template.HasAttribute(element, "href") || template.HasAttribute(element, "tabindex") && !template.IsStaticValue(element, "tabindex", "-1") ||
			coreautofocus.IsKnownTabStop(element, ancestors)
	})
}

// isButton leaves out a component, which may do anything with the role it is given. Svelte's own element for a computed tag
// passes it on.
func isButton(element *template.MarkupElement) bool {
	if !element.IsIntrinsic && element.TagName != "svelte:element" {
		return false
	}
	if template.HasAttribute(element, "role") {
		role, _ := template.StaticAttributeText(element, "role")
		return strings.EqualFold(strings.TrimSpace(role), "button")
	}
	return element.TagName == "button"
}
