package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const outOfReachReason = "An aria-hidden ancestor keeps screen readers away from this element and `tabindex=\"-1\"` keeps it out of the Tab order, so nobody meets it."

// keptOutOfReach is true for an element out of the Tab order below a wrapper that stays hidden from assistive technology,
// such as the spam trap of an embedded form.
func keptOutOfReach(chain []*template.MarkupElement, context *RuleContext) bool {
	element := chain[len(chain)-1]
	return writtenOrExpression(element, "tabindex", context.Document) == "-1" &&
		slices.ContainsFunc(chain[:len(chain)-1], func(ancestor *template.MarkupElement) bool { return staysAriaHidden(ancestor, context.Document) })
}

// No drawer slides in from this far away, so what stands there is never meant to be seen.
var farOffScreenStyle = regexp.MustCompile(`(?:left|top)\s*:\s*-\d{4,}`)
var screenReaderClass = regexp.MustCompile(`(?:^|\s)(?:sr-only|visually-hidden)(?:\s|$)`)

// staysAriaHidden: widgets find what they show again by an id, a class, a role or data. A wrapper with none of them,
// or one that is also placed out of sight in a way no widget opens from, is hidden for good.
func staysAriaHidden(element *template.MarkupElement, document *template.MarkupDocument) bool {
	if !element.IsIntrinsic || element.HasSpreadAttributes || !hasStaticAriaHidden(element) {
		return false
	}
	if isPlacedOutOfSight(element, document) {
		return true
	}
	return !slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		return attribute.Name != "aria-hidden" && (attribute.Name != "style" || attribute.Value.Kind != staticValueKind)
	})
}

// isPlacedOutOfSight: a drawer waits a few hundred pixels beside the page and a dialog fades in from no opacity, both
// opened by a script. JSX sets a literal `aria-hidden` on each render, so there any such style will do.
func isPlacedOutOfSight(element *template.MarkupElement, document *template.MarkupDocument) bool {
	style := strings.ToLower(writtenOrExpression(element, "style", document))
	if jsxSource.Test(document.File) {
		return offscreenStyle.MatchString(style) || invisibleClass.MatchString(writtenOrExpression(element, "classname", document))
	}
	class, _ := template.StaticAttributeText(element, "class")
	return farOffScreenStyle.MatchString(style) || screenReaderClass.MatchString(class)
}
