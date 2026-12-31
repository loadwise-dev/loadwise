package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// submitsItsForm accepts a click that runs what the form around it runs on submit, when Enter or a button submits it.
func submitsItsForm(element *template.MarkupElement, context *RuleContext) bool {
	for index := len(context.Ancestors) - 1; index >= 0; index-- {
		form := context.Ancestors[index]
		if form.TagName == "form" || form.TagName == "Form" {
			return runsOnSubmit(form, element, context.Document) && keyboardSubmits(form, context.Ancestors[:index], context.Document)
		}
	}
	return false
}

func runsOnSubmit(form, element *template.MarkupElement, document *template.MarkupDocument) bool {
	submit := template.AttributeNamed(form, "onsubmit")
	if submit == nil {
		submit = template.AttributeNamed(form, "onngsubmit")
	}
	handler := strings.TrimSpace(handlerSource(document, submit))
	// `ready ? save : undefined` leaves the form without an action the rest of the time.
	if handler == "" || onlyWhile.MatchString(handler) {
		return false
	}
	calls := handlerCalls(handler)
	return calls != "" && calls == handlerCalls(handlerSource(document, template.AttributeNamed(element, "onclick")))
}

// keyboardSubmits: a submit button does it, and so does Enter in the only field of a form without buttons.
func keyboardSubmits(form *template.MarkupElement, ancestors []*template.MarkupElement, document *template.MarkupDocument) bool {
	if rendersInside(form, ancestors, document, submitsWhenPressed) {
		return true
	}
	var fields []*template.MarkupElement
	for _, part := range template.WalkElements(form.Children) {
		// Enter clicks the first submit button, and does nothing while that one is disabled.
		if isButton(part) && !template.IsStaticValue(part, "type", "button") && !template.IsStaticValue(part, "type", "reset") {
			return false
		}
		if mayTakeText(part) {
			fields = append(fields, part)
		}
	}
	return len(fields) == 1 && rendersInside(form, ancestors, document, func(part *template.MarkupElement, path []*template.MarkupElement) bool {
		return part == fields[0] && isLineOfText(part) && !part.HasSpreadAttributes && canDelegateActivation(part, path) &&
			!handlesKeys(part, document) && !slices.ContainsFunc(path[len(ancestors):], func(around *template.MarkupElement) bool { return handlesKeys(around, document) })
	})
}

// submitsWhenPressed leaves out a button for another form, and one with a click handler, which may cancel the submit.
func submitsWhenPressed(button *template.MarkupElement, path []*template.MarkupElement) bool {
	isSubmit := template.IsStaticValue(button, "type", "submit") || button.TagName == "button" && !template.HasAttribute(button, "type")
	return isSubmit && isButton(button) && !button.HasSpreadAttributes && !hasAnyAttribute(button, []string{"form", "onclick"}) &&
		canDelegateActivation(button, path)
}

var keyHandler = regexp.MustCompile(`(?i)key(?:down|press)`)

// handlesKeys: a key handler can keep Enter from submitting. The parsed attributes leave out one that only cancels keys.
func handlesKeys(part *template.MarkupElement, document *template.MarkupDocument) bool {
	return keyHandler.MatchString(ownTag(part, document))
}

// mayTakeText also counts the components that could render a field, because a second field stops Enter from submitting.
func mayTakeText(part *template.MarkupElement) bool {
	if part.TagName == "input" || textFieldName.MatchString(part.TagName) || strings.HasSuffix(part.TagName, "Control") || strings.HasSuffix(part.TagName, "Field") {
		return true
	}
	return !part.IsIntrinsic && !strings.HasSuffix(part.TagName, "Icon") && hasAnyAttribute(part, []string{"onchange", "value", "name"})
}

var lineOfTextTypes = map[string]bool{"text": true, "search": true, "email": true, "url": true, "tel": true, "password": true, "number": true}

// isLineOfText accepts a native input, and a component that is told to be one by its type.
func isLineOfText(field *template.MarkupElement) bool {
	name := strings.ToLower(field.TagName)
	if strings.HasSuffix(name, "textarea") || strings.HasSuffix(name, "select") {
		return false
	}
	kind, _ := template.StaticAttributeText(field, "type")
	return lineOfTextTypes[kind] && !template.HasAttribute(field, "as") || field.TagName == "input" && !template.HasAttribute(field, "type")
}
