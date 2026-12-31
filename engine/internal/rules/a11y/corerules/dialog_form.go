package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

type formReferencesKey struct{}

var formReference = regexp.MustCompile(`\sform\s*=\s*["']([^"'<>]+)["']`)

// hasControlOutside is true when a `form="id"` elsewhere ties another control to this form.
func hasControlOutside(form *template.MarkupElement, document *template.MarkupDocument) bool {
	id, written := template.StaticAttributeText(form, "id")
	if !written || id == "" {
		return false
	}
	referenced := document.Memo(formReferencesKey{}, func() any {
		ids := map[string]bool{}
		for _, found := range formReference.FindAllStringSubmatch(document.Text, -1) {
			ids[found[1]] = true
		}
		return ids
	}).(map[string]bool)
	return referenced[id]
}

var formOpeningOnly = regexp.MustCompile(`^<form(?:[^<>"'{}]|"[^"]*"|'[^']*'|\{[^{}]*\})*>\s*(?:<!--(?s:.*?)-->\s*)*$`)
var onlyFormEndFollows = regexp.MustCompile(`^</button\s*>\s*(?:<!--(?s:.*?)-->\s*)*</form\s*>`)

// closesItsDialog is true for the only thing in a `<form method="dialog">`: such a form has no other purpose than to
// close the dialog when submitted. A button beside fields or other buttons may not mean to close it.
func closesItsDialog(button, form *template.MarkupElement, document *template.MarkupDocument) bool {
	if method, _ := template.StaticAttributeText(form, "method"); !strings.EqualFold(method, "dialog") {
		return false
	}
	if submitHandler(form) != nil || form.HasSpreadAttributes || template.HasAttribute(button, "formmethod") ||
		template.HasAttribute(button, "formaction") || hasControlOutside(form, document) || len(form.Children) != 1 || form.Children[0] != button {
		return false
	}
	// Text or a template expression beside the button may render further controls.
	formText := template.TextFrom(document, form.Line, form.Column)
	buttonText := template.TextFrom(document, button.Line, button.Column)
	if len(buttonText) > len(formText) || !formOpeningOnly.MatchString(formText[:len(formText)-len(buttonText)]) {
		return false
	}
	end := strings.Index(buttonText, "</button")
	// After a self-closing button the next end tag belongs to a later one.
	return end >= 0 && !strings.Contains(buttonText[1:end], "<button") && onlyFormEndFollows.MatchString(buttonText[end:])
}
