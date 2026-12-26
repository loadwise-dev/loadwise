package coreautofocus

import (
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A guard that leaves a delegating handler unless the click landed on a link or a button.
var onlyControlsGuard = regexp.MustCompile(`if\s*\(\s*(?:` +
	`!\s*\(\s*[\w$.?]*[tT]arget\s+instanceof\s+HTML(?:Anchor|Button)Element\s*\)|` +
	`[\w$.?]*(?:tagName|nodeName)(?:\??\.toLowerCase\(\))?\s*!==?\s*['"](?i:a|button)['"]` +
	`)\s*\)\s*(?:\{\s*)?return\b`)
var statementCall = regexp.MustCompile(`([A-Za-z_$][\w$]*)\s*\(`)
var guardCalls = map[string]bool{"preventDefault": true, "stopPropagation": true, "toLowerCase": true}

// servesOnlyControls: before anything else the handler returns for a target that is not a link or a button, which a
// keyboard activates itself and whose click bubbles up to the handler.
func servesOnlyControls(body string) bool {
	_, statements, opened := strings.Cut(body, "{")
	guard := onlyControlsGuard.FindStringIndex(statements)
	if !opened || guard == nil {
		return false
	}
	return !slices.ContainsFunc(statementCall.FindAllStringSubmatch(statements[:guard[0]], -1), func(call []string) bool {
		return !guardCalls[call[1]] && call[1] != "if"
	})
}

var focusesNamedField = regexp.MustCompile(`^(?:this\.)?(?:set|move|give)?[Ff]ocus(?:To|On)?(?:Input|Field|Editor|Textarea)$`)

// movesFocusToField accepts a handler that another file declares and whose name says it only focuses the field the
// element holds.
func movesFocusToField(element *template.MarkupElement, document *template.MarkupDocument) bool {
	handler := handlerSource(document, template.AttributeNamed(element, "onclick"))
	return len(element.Children) > 0 && focusesNamedField.MatchString(handler) && declaredBody(document, handler) == ""
}

var keyNames = regexp.MustCompile(`['"](?:Enter|Space| )['"]`)

// answersKeys reports that the key handler runs the function when Enter or Space is pressed, with no break or return
// between the key and the call.
func answersKeys(body, name string) bool {
	call := regexp.MustCompile(`(?:^|[^\w$])` + regexp.QuoteMeta(name) + `\(`)
	for _, key := range keyNames.FindAllStringIndex(body, -1) {
		after := body[key[1]:]
		found := call.FindStringIndex(after)
		if found != nil && !strings.Contains(after[:found[0]], "break") && !strings.Contains(after[:found[0]], "return") {
			return true
		}
	}
	return false
}

// repeatsAncestorKeys accepts a click that an enclosing Tab stop also runs from the keyboard.
func repeatsAncestorKeys(element *template.MarkupElement, context *RuleContext) bool {
	name := clickHandlerName(element, context.Document)
	if name == "" {
		return false
	}
	return slices.ContainsFunc(context.Ancestors, func(ancestor *template.MarkupElement) bool {
		focus := template.AttributeNamed(ancestor, "tabindex")
		if focus == nil || strings.HasPrefix(strings.TrimSpace(template.WrittenValue(context.Document, focus)), "-") {
			return false
		}
		return slices.ContainsFunc(ancestor.Attributes, func(attribute *template.MarkupAttribute) bool {
			if !template.KeyboardHandlerNames.Has(attribute.Name) {
				return false
			}
			handler := namedHandler.FindStringSubmatch(strings.TrimSpace(handlerSource(context.Document, attribute)))
			return handler != nil && answersKeys(handlerBody(context, handler[1]), name)
		})
	})
}

// holdsSharedConditionButton accepts `const toggle = flag ? ... : undefined` on a wrapper whose `{flag && <button>}`
// child has no handler of its own: the button exists exactly when the wrapper acts, and its click reaches it.
func holdsSharedConditionButton(element *template.MarkupElement, context *RuleContext, ancestors []*template.MarkupElement) bool {
	document := context.Document
	buttons := slices.DeleteFunc(slices.Clone(element.Children), func(child *template.MarkupElement) bool {
		return !isButton(child) || child.HasSpreadAttributes || hasAnyAttribute(child, ownActionNames) || !canDelegateActivation(child, ancestors)
	})
	name := clickHandlerName(element, document)
	// Few elements hold such a button, and the search below reads the whole page.
	if name == "" || len(buttons) == 0 {
		return false
	}
	condition := regexp.MustCompile(`\bconst\s+` + regexp.QuoteMeta(name) + `\s*=\s*([\w$]+)\s*\?[^;\n]*:\s*undefined\b`).FindStringSubmatch(document.Text)
	if condition == nil {
		return false
	}
	guard := regexp.MustCompile(`\{\s*` + regexp.QuoteMeta(condition[1]) + `\s*&&\s*\(?\s*$`)
	return slices.ContainsFunc(buttons, func(button *template.MarkupElement) bool {
		before := len(document.Text) - len(template.TextFrom(document, button.Line, button.Column))
		return guard.MatchString(document.Text[max(before-len(condition[1])-guardLead, 0):before])
	})
}

// The room `{`, `&&`, `(` and the line break with its indentation take before a guarded element.
const guardLead = 80

var keyboardCursor = regexp.MustCompile(`[\w$]+\s*===\s*((?:active|highlighted|focused)(?:Suggestion|Option|Result)(?:Index)?|highlightedIndex)\b`)

// marksOwnersCursor accepts an item of a list that is told which option is current: whoever keeps that index moves it
// with the arrow keys, as a combobox does from its text field.
func marksOwnersCursor(element *template.MarkupElement, document *template.MarkupDocument) bool {
	if !element.IsConditional || !isScriptFile(document.File) || (element.TagName != "li" && element.TagName != "div") {
		return false
	}
	return document.Memo(ownersCursorKey{}, func() any { return receivesCursor(document.Text) }).(bool)
}

type ownersCursorKey struct{}

func receivesCursor(source string) bool {
	cursor := keyboardCursor.FindStringSubmatch(source)
	if cursor == nil {
		return false
	}
	name := regexp.QuoteMeta(cursor[1])
	// Destructured from the props, not kept in this component's own state.
	received := regexp.MustCompile(`(?s)\{[^{}=;]*\b` + name + `\b[^{}=;]*\}\s*(?:=\s*(?:this\.)?props\b|(?::\s*[\w$.]+)?\s*\)\s*(?:=>|\{))`)
	return received.MatchString(source)
}

// repeatsInsideRow reads an Angular row on its own: a surrounding `@if` or `@for` marks every control in it
// conditional, although the control renders whenever the row does.
func repeatsInsideRow(element *template.MarkupElement, context *RuleContext) bool {
	if !element.IsConditional || !strings.HasSuffix(context.Document.File, ".html") {
		return false
	}
	row := angularRow(context.Document, element)
	if row == nil || len(row.Roots) != 1 {
		return false
	}
	alone := *context
	alone.Document, alone.Ancestors = row, nil
	return repeatsElsewhere(row.Roots[0], &alone)
}
