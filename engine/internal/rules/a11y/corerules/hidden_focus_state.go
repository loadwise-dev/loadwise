package corerules

import (
	"regexp"
	"slices"
	"strings"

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

var exposingWritePattern = regexp.MustCompile(exposingWrite)

// scriptToggledReason reads the script of the same file: a container it looks up by id and exposes again is hidden
// from assistive technology only while it is closed.
func scriptToggledReason(element *template.MarkupElement, context *RuleContext) string {
	text := context.Document.Text
	if !strings.Contains(text, "aria-hidden") && !strings.Contains(text, "ariaHidden") {
		return ""
	}
	if !exposingWritePattern.MatchString(text) {
		return ""
	}
	for _, container := range append(slices.Clone(context.Ancestors), element) {
		if !hasStaticAriaHidden(container) {
			continue
		}
		id, _ := template.StaticAttributeText(container, "id")
		if id == "" || !scriptExposes(text, id) {
			return ""
		}
	}
	return "A script in this file shows this container and updates its aria-hidden. Check that its controls are out of the tab order while it is closed."
}

func scriptExposes(text, id string) bool {
	quoted := regexp.QuoteMeta(id)
	lookup := `(?:getElementById\(\s*["']` + quoted + `["']\s*\)|querySelector\(\s*["']#` + quoted + `["']\s*\))`
	if regexp.MustCompile(lookup + exposingWrite).MatchString(text) {
		return true
	}
	for _, binding := range regexp.MustCompile(`([A-Za-z_$][\w$]*)\s*=\s*(?:document\.)?`+lookup).FindAllStringSubmatch(text, -1) {
		if regexp.MustCompile(`(?:^|[^\w$.])` + regexp.QuoteMeta(binding[1]) + exposingWrite).MatchString(text) {
			return true
		}
	}
	return false
}
