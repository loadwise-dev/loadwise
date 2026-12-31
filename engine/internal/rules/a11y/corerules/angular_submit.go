package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// Directives whose host element gets type="submit" from the library itself.
var submitSettingDirectives = []string{"matsteppernext", "cdksteppernext"}

func setsSubmitType(button *template.MarkupElement) bool {
	return slices.ContainsFunc(submitSettingDirectives, func(name string) bool { return template.HasAttribute(button, name) })
}

var angularFormName = regexp.MustCompile(`(?:#([\w$]+)\s*=\s*["']ngForm["']|\[formGroup\]\s*=\s*["']([\w$.]+)["'])`)
var formOpeningTag = regexp.MustCompile(`^<form(?:[^<>"']|"[^"]*"|'[^']*')*>`)

// isOnlySubmitOfItsForm is true for the one submit button of a form Angular handles, when the validity of that very
// form disables it.
func isOnlySubmitOfItsForm(button, form *template.MarkupElement, document *template.MarkupDocument) bool {
	disabled := template.AttributeNamed(button, "disabled")
	if disabled == nil || template.HasAttribute(form, "action") || template.HasAttribute(form, "ngnoform") || hasControlOutside(form, document) {
		return false
	}
	condition := template.WrittenValue(document, disabled)
	tag := formOpeningTag.FindString(template.TextFrom(document, form.Line, form.Column))
	if !slices.ContainsFunc(angularFormName.FindAllStringSubmatch(tag, -1), func(found []string) bool {
		return disabledByValidity(condition, found[1]+found[2])
	}) {
		return false
	}
	submitControls := 0
	for _, control := range template.WalkElements(form.Children) {
		if maySubmit(control) || isSubmitComponent(control) {
			submitControls++
		}
		if submitControls > 1 {
			return false
		}
	}
	return submitControls == 1
}

// isSubmitComponent: a library button such as `<p-button type="submit">` renders a submit button of its own.
func isSubmitComponent(control *template.MarkupElement) bool {
	return control.TagName != "button" && control.TagName != "input" && template.IsStaticValue(control, "type", "submit")
}

// disabledByValidity reads `name.invalid` and `!name.valid`, also through `.form` or `.control`, as a whole
// alternative of the condition: negated, compared or joined with `&&` it no longer disables every invalid form.
func disabledByValidity(condition, name string) bool {
	quoted := regexp.QuoteMeta(name) + `(?:\??\.(?:form|control))?\??\.`
	validity := regexp.MustCompile(`^\s*(?:` + quoted + `invalid|!\s*` + quoted + `valid)\s*$`)
	return slices.ContainsFunc(strings.Split(condition, "||"), validity.MatchString)
}
