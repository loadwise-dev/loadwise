package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const hiddenFormReason = "This control is in a <form hidden> that has no button of its own, and nothing in this file reveals it, so it is never shown and needs no label. Check that no other code reveals the form."

// A script that shows a hidden element again writes its `hidden` property or attribute.
var revealsHidden = regexp.MustCompile(`\.hidden\b|\[\s*["']hidden["']\s*\]|(?:remove|toggle)Attribute\(\s*["']hidden["']`)

type hiddenFormKey struct{ form *template.MarkupElement }

// isInUnusedHiddenForm is true for a control of a form that is written hidden and that nobody can send by hand: a
// script posts such a form, or a host reads it at build time.
func isInUnusedHiddenForm(context *RuleContext) bool {
	if context.HasStylesheet {
		return false
	}
	return slices.ContainsFunc(context.Ancestors, func(ancestor *template.MarkupElement) bool {
		if ancestor.TagName != "form" || !isVisuallyHiddenInStaticHtml(ancestor) {
			return false
		}
		return context.Document.Memo(hiddenFormKey{ancestor}, func() any {
			return isNeverRevealedForm(ancestor, context.Document)
		}).(bool)
	})
}

// isNeverRevealedForm: a class or a style can override `hidden`, and a button or a component of the form suggests that
// somebody gets to see it.
func isNeverRevealedForm(form *template.MarkupElement, document *template.MarkupDocument) bool {
	if form.HasSpreadAttributes || hasControlOutside(form, document) || revealsHidden.MatchString(document.Text) {
		return false
	}
	restyled := slices.ContainsFunc(form.Attributes, func(attribute *template.MarkupAttribute) bool {
		return strings.Contains(attribute.Name, "class") || strings.Contains(attribute.Name, "style")
	})
	return !restyled && !slices.ContainsFunc(template.WalkElements(form.Children), mayBeUsedByHand)
}

func mayBeUsedByHand(element *template.MarkupElement) bool {
	switch {
	case !element.IsIntrinsic:
		return element.TagName != ""
	case element.TagName == "button":
		return true
	case element.TagName == "input":
		return template.IsStaticValue(element, "type", "submit") || template.IsStaticValue(element, "type", "image") ||
			template.IsStaticValue(element, "type", "button")
	}
	return false
}
