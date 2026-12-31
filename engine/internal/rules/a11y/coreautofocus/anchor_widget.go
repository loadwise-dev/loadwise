package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const operableWidgetReason = "The anchor has a widget role, a Tab stop and a handler for Enter or Space, so it is announced and works without a destination."

// Widgets that Enter activates. A button must answer Space as well, which actsAsButton asks for.
var enterWidgetRoles = []string{"tab", "menuitem", "menuitemcheckbox", "menuitemradio", "option", "treeitem"}

var activationKey = regexp.MustCompile(`(?i:\.(?:enter|space)\b|\b(?:enter|space(?:bar)?)\b)|['"\x60] ['"\x60]|\b(?:keyCode|which)\s*===?\s*(?:13|32)\b`)

// actsAsWidget accepts an anchor that spells out a widget: its role, a place in the Tab order and an activation key.
func actsAsWidget(element *template.MarkupElement, document *template.MarkupDocument) bool {
	if !slices.Contains(enterWidgetRoles, template.ExplicitRole(element)) ||
		!template.HasAttribute(element, "tabindex") || !IsKnownTabStop(element, nil) {
		return false
	}
	return slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		written := template.TextFrom(document, attribute.Line, attribute.Column)
		name, _, _ := strings.Cut(written[:min(len(written), longestTag)], "=")
		if !template.KeyboardHandlerNames.Has(attribute.Name) && !keyEventName.MatchString(name) {
			return false
		}
		handler := keyHandlerCode(document, handlerSource(document, attribute))
		return activationKey.MatchString(name+" "+handler) && !leavesOnActivation.MatchString(handler) && !onlyKeepsKeyBack.MatchString(handler)
	})
}

var keyEventName = regexp.MustCompile(`(?i)^[(@]?(?:on:?|v-on:)?key(?:down|up|press)\b`)

// A handler that returns as soon as it sees the key does nothing with it.
var leavesOnActivation = regexp.MustCompile(`(?:[^!=]===?\s*(?:['"\x60](?:Enter|\s|Space|Spacebar)['"\x60]|13|32))\s*\)\s*\{?\s*return\s*(?:;|\}|false\b)`)

// Calls that keep the key from the browser or from other handlers activate nothing, and neither does an empty handler.
var onlyKeepsKeyBack = regexp.MustCompile(`^["'\s]*(?:[^{]*\{)?\s*(?:if\s*\([^()]*\)\s*\{?\s*)?(?:[\w$]+\.(?:preventDefault|stopPropagation|stopImmediatePropagation)\(\s*\)\s*;?\s*)*["'\s};]*$`)

var boundMethod = regexp.MustCompile(`^\s*(?:this\.)?([A-Za-z_$][\w$]*)\.bind\(\s*this\b[\s\S]*\)\s*$`)

// keyHandlerCode is what a key handler runs, also behind `this.handleKey.bind(this, item)`, whose method says which
// keys it answers.
func keyHandlerCode(document *template.MarkupDocument, handler string) string {
	bound := boundMethod.FindStringSubmatch(handler)
	if bound == nil {
		return factsOf(document, handler).body
	}
	// Outside scripts nothing binds this way, and two classes may each have such a method.
	if !isScriptFile(document.File) {
		return ""
	}
	return answersActivation(onlyBody(&RuleContext{Document: document}, bound[1]))
}
