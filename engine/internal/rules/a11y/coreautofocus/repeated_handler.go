package coreautofocus

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

var nativeControlTags = jskit.SetOf("button", "input", "select", "a")

// The usual names of components that render a native control. Any other component may ignore the handler it is given.
var controlComponentName = jsre.MustCompile(`(?:Button|Checkbox|Switch|Radio|MenuItem|ActionIcon)$`, "")

var activationHandlerNames = []string{"onclick", "onchange", "oncheckedchange", "onselect", "onpress"}

// repeatsNestedControl accepts a wrapper that only enlarges the click area of a control inside it: both have the same
// handler, so a keyboard user reaches the action through the control.
func repeatsNestedControl(wrapper *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	click := template.AttributeNamed(wrapper, "onclick")
	if click == nil || click.HandlerText == "" {
		return false
	}
	return holdsControlWithHandler(wrapper, onOneLine(click.HandlerText), append(append([]*template.MarkupElement{}, ancestors...), wrapper))
}

func holdsControlWithHandler(parent *template.MarkupElement, handler string, ancestors []*template.MarkupElement) bool {
	for _, child := range parent.Children {
		// A control that may be missing or hidden leaves the wrapper as the only way to the action.
		if child.IsConditional || template.IsPossiblyHidden(child) {
			continue
		}
		if isReachableControl(child, ancestors) && activatesWith(child, handler) {
			return true
		}
		if holdsControlWithHandler(child, handler, append(ancestors[:len(ancestors):len(ancestors)], child)) {
			return true
		}
	}
	return false
}

func isReachableControl(element *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	if element.HasSpreadAttributes || !canDelegateActivation(element, ancestors) {
		return false
	}
	if element.TagName == "a" {
		return template.HasAttribute(element, "href")
	}
	return nativeControlTags[element.TagName] || controlComponentName.Test(element.TagName)
}

// onOneLine drops the line breaks and indentation, which differ between a wrapper and what it holds.
func onOneLine(handler string) string {
	return strings.Join(strings.Fields(handler), " ")
}

func activatesWith(control *template.MarkupElement, handler string) bool {
	for _, name := range activationHandlerNames {
		if attribute := template.AttributeNamed(control, name); attribute != nil && onOneLine(attribute.HandlerText) == handler {
			return true
		}
	}
	return false
}
