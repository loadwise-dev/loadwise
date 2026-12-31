package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocus"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A flat style object whose own display is "none"; a nested selector or a condition does not count.
var undisplayedStyleObject = regexp.MustCompile(`^\s*\{?\s*(?:[\w"'-]+\s*:\s*(?:"[^"]*"|'[^']*'|[\w.-]+)\s*,\s*)*display\s*:\s*["']none["']\s*(?:,\s*[\w"'-]+\s*:\s*(?:"[^"]*"|'[^']*'|[\w.-]+)\s*)*,?\s*\}?\s*$`)

// undisplayedByStyleObject is true when a `css` or `sx` object of the control or an ancestor removes it from the page,
// so that it cannot be focused at all.
func undisplayedByStyleObject(element *template.MarkupElement, context *RuleContext) bool {
	undisplayed := func(candidate *template.MarkupElement) bool {
		return slices.ContainsFunc(candidate.Attributes, func(attribute *template.MarkupAttribute) bool {
			return (attribute.Name == "css" || attribute.Name == "sx") && attribute.Value.Kind == dynamicValueKind &&
				undisplayedStyleObject.MatchString(template.WrittenValue(context.Document, attribute))
		})
	}
	return undisplayed(element) || slices.ContainsFunc(context.Ancestors, undisplayed)
}

// A write that exposes the element again: removing aria-hidden, or setting anything but a literal "true".
const exposingWrite = `\??\.(?:removeAttribute\(\s*["']aria-hidden["']|setAttribute\(\s*["']aria-hidden["']\s*,\s*(?:[^"'t\s]|["']false|t[^r])|ariaHidden\s*=\s*(?:["']false|null))`

var exposes = regexp.MustCompile(`^` + exposingWrite)
var exposedVariable = regexp.MustCompile(`(?:^|[^\w$.])([A-Za-z_$][\w$]*)\??\.(?:removeAttribute|setAttribute|ariaHidden)`)
var containerLookup = regexp.MustCompile(`(?:([A-Za-z_$][\w$]*)\s*=\s*(?:document\.)?)?` +
	`(?:getElementById\(\s*["']|querySelector\(\s*["']#)([^"'\n]*)["']\s*\)`)

type exposedIdsKey struct{}

// idsExposedByScript holds the ids of the elements that the script of the same file exposes again.
func idsExposedByScript(document *template.MarkupDocument) map[string]bool {
	return document.Memo(exposedIdsKey{}, func() any {
		// Every match of containerLookup holds one of these; most pages hold neither.
		if !strings.Contains(document.Text, "getElementById(") && !strings.Contains(document.Text, "querySelector(") {
			return map[string]bool{}
		}
		return coreautofocus.IdsChanged(document.Text, containerLookup, exposedVariable, exposes)
	}).(map[string]bool)
}

// scriptToggledReason reads the script of the same file: a container it looks up by id and exposes again is hidden
// from assistive technology only while it is closed.
func scriptToggledReason(element *template.MarkupElement, context *RuleContext) string {
	exposed := idsExposedByScript(context.Document)
	for _, container := range append(slices.Clone(context.Ancestors), element) {
		if !hasStaticAriaHidden(container) {
			continue
		}
		id, _ := template.StaticAttributeText(container, "id")
		if id == "" || !exposed[id] {
			return ""
		}
	}
	return "A script in this file shows this container and updates its aria-hidden. Check that its controls are out of the tab order while it is closed."
}
