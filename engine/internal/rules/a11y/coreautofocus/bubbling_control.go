package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// Pressing Enter or Space on a native button, and Space on a native checkbox, makes the browser fire a click that
// travels up. With no handler on the control, the element around it answers that click like one of the mouse.

const (
	bubblingButtonReason   = "The element holds a named native button without a handler of its own. Enter or Space on it sends a click that reaches the element."
	bubblingCheckboxReason = "The element holds a native checkbox that nothing else listens to. Space on it sends a click that reaches the element."
)

// What a click of the mouse has and one of a key does not, or what tells a click on the control from one beside it.
var asksHowClicked = regexp.MustCompile(`\b(?:client|offset|page|screen|layer|movement)[XY]\b|\bgetBoundingClientRect\b|\belementFromPoint\b|\.(?:detail|pointerType|srcElement|composedPath|relatedTarget)\b|\btarget\b`)
var handsEventOn = regexp.MustCompile(`[(,]\s*(?:e|ev|evt|event|\$event)(?:\.nativeEvent)?\s*[,)]`)
var startsFunction = regexp.MustCompile(`^\s*(?::[^={]*)?(?:=>|\{)`)
var onlyName = regexp.MustCompile(`^(?:this\.|props\.)?[A-Za-z_$][\w$]*$`)

// mayIgnoreControl: the handler asks how or where the click was made, or hands the event to code that may.
func mayIgnoreControl(code string) bool {
	return asksHowClicked.MatchString(code) || slices.ContainsFunc(handsEventOn.FindAllStringIndex(code, -1), func(found []int) bool {
		return !startsFunction.MatchString(code[found[1]:])
	})
}

var controlTag = regexp.MustCompile(`<(?:button|input)\b`)

// bubblesFromControl says which native control inside the element sends its keyboard click to it, "" for none. Unlike
// the checks before it, it reads a computed Tab order, a computed style and the components in between.
func bubblesFromControl(element *template.MarkupElement, context *RuleContext) string {
	document := context.Document
	if !slices.ContainsFunc(template.WalkElements(element.Children), func(part *template.MarkupElement) bool { return isNativeSender(part) }) {
		return ""
	}
	click := template.AttributeNamed(element, "onclick")
	handler := handlerSource(document, click)
	body := namedBody(context, handler)
	// A handler from elsewhere gets the event and may leave out clicks on buttons.
	isUnread := body == "" && onlyName.MatchString(strings.TrimSpace(handler))
	if !answersEveryClick(click, document) || mayIgnoreControl(handler+"\n"+body) || skipsButtonClicks(element, context) {
		return ""
	}
	alone := withoutOuterBlocks(element, document)
	if alone == nil {
		return ""
	}
	reason := ""
	sendsClick := func(control *template.MarkupElement, path []*template.MarkupElement) bool {
		switch {
		case control.TagName == "button" && !isUnread && isSendingButton(control, path, context):
			reason = bubblingButtonReason
		case isLoneCheckbox(control, alone, document):
			reason = bubblingCheckboxReason
		}
		return reason != ""
	}
	letsClickThrough(alone, context.Ancestors, context, sendsClick)
	return reason
}

func isNativeSender(part *template.MarkupElement) bool {
	return part.TagName == "button" || keyboardInput(part)
}

// letsClickThrough searches what always shows with the element and passes a click on.
func letsClickThrough(element *template.MarkupElement, path []*template.MarkupElement, context *RuleContext, accepts func(part *template.MarkupElement, path []*template.MarkupElement) bool) bool {
	inside := append(path[:len(path):len(path)], element)
	return slices.ContainsFunc(element.Children, func(child *template.MarkupElement) bool {
		if child.IsConditional || !staysVisible(child, context) || hiddenAtEveryWidth(child) {
			return false
		}
		if isNativeSender(child) {
			return !child.HasSpreadAttributes && availableControl(withoutComputedStyle(child), inside) && staysInTabOrder(child, context.Document) &&
				!hasHandler(child) && accepts(child, inside)
		}
		passes := child.IsIntrinsic && !template.HasAttribute(child, "onclick") && !child.HasSpreadAttributes ||
			!child.IsIntrinsic && !hasHandlerNamed(child, "onclick") && (tooltipName.MatchString(child.TagName) || onlyLaysOut(child.TagName, context))
		return passes && letsClickThrough(child, inside, context, accepts)
	})
}

func hasHandler(control *template.MarkupElement) bool {
	return slices.ContainsFunc(control.Attributes, func(attribute *template.MarkupAttribute) bool { return strings.HasPrefix(attribute.Name, "on") })
}

func hasHandlerNamed(part *template.MarkupElement, name string) bool {
	return slices.ContainsFunc(part.Attributes, func(attribute *template.MarkupAttribute) bool { return strings.HasPrefix(attribute.Name, name) })
}

var rovingOrder = regexp.MustCompile(`\?\s*0\s*:\s*-1\b|\?\s*-1\s*:\s*0\b`)

// staysInTabOrder accepts a Tab stop that moves through a list: one entry has 0 and the others -1.
func staysInTabOrder(control *template.MarkupElement, document *template.MarkupDocument) bool {
	order := template.AttributeNamed(control, "tabindex")
	if order == nil {
		return true
	}
	if order.Value.Kind == template.MarkupValueStatic {
		return hasNonnegativeTabindex(order.Value.Text)
	}
	written := strings.TrimSpace(template.WrittenValue(document, order))
	if rovingOrder.MatchString(written) || hasNonnegativeTabindex(written) {
		return true
	}
	// The component around the row hands it the order.
	return identifier.MatchString(written) && regexp.MustCompile(`\b`+regexp.QuoteMeta(written)+`\s*=\s*\{?[^{};]*(?:`+rovingOrder.String()+`)`).MatchString(document.Text)
}

// Code with a reference to the button, or a library that opens a menu with it, may answer and stop its click.
var operatedFromOutside = []string{"ref", "aria-haspopup"}

func isSendingButton(button *template.MarkupElement, path []*template.MarkupElement, context *RuleContext) bool {
	named := hasAnyAttribute(button, []string{"aria-label", "aria-labelledby", "title"}) || showsText(button, context.Document) || holdsText(button, context.Document)
	inForm := slices.ContainsFunc(path, func(step *template.MarkupElement) bool { return strings.EqualFold(step.TagName, "form") })
	return named && !hasAnyAttribute(button, declaredActions) && !hasAnyAttribute(button, operatedFromOutside) && !submitsForm(button, inForm)
}

// What reads or sets the state of a checkbox. Without any of these its only use is the click it sends.
var checkboxLinks = []string{"name", "id", "form", "checked", "value", "modelvalue", "readonly", "required"}

// isLoneCheckbox: the checkbox is all the element holds, or nothing in the project can read its state.
func isLoneCheckbox(control, element *template.MarkupElement, document *template.MarkupDocument) bool {
	if !keyboardInput(control) || slices.ContainsFunc(control.Attributes, func(attribute *template.MarkupAttribute) bool { return attribute.TwoWayBinding }) {
		return false
	}
	// Code that holds a reference to the checkbox can operate it by itself.
	if template.HasAttribute(control, "ref") || strings.Contains(ownTag(control, document), "bind:this") {
		return false
	}
	content := writtenContent(element, document)
	alone := len(element.Children) == 1 && element.Children[0] == control && strings.HasPrefix(content, "<input") && contentStart(content) == len(content)
	return alone || !hasAnyAttribute(control, checkboxLinks)
}

type laysOutKey struct{ component string }

var renderedChildren = regexp.MustCompile(`\{\s*(?:props\.)?children\s*\}`)
var choosesOutput = regexp.MustCompile(`(?:&&|\?|:)\s*\(?\s*(?:<[^<>]*>\s*)?\{?\s*(?:props\.)?children\b|\breturn\s+null\b|\bcreatePortal\b`)

// onlyLaysOut accepts a layout component of a kit, and one of the project that always renders what it is given and
// leaves its clicks alone.
func onlyLaysOut(component string, context *RuleContext) bool {
	if layoutComponent.MatchString(component) {
		return true
	}
	return context.Document.Memo(laysOutKey{component}, func() any {
		source := componentSource(component, context)
		return len(renderedChildren.FindAllString(source, 2)) == 1 && !choosesOutput.MatchString(source) &&
			!stopsClick.MatchString(source) && !strings.Contains(source, "preventDefault") && !controlTag.MatchString(source) &&
			len(returnedMarkup.FindAllString(source, 2)) < 2
	}).(bool)
}
