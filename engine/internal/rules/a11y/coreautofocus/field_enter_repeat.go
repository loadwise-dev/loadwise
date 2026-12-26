package coreautofocus

import (
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A search or save icon beside a text field often runs what pressing Enter in that field runs.

// How far up a field still reads as standing next to the element.
const nearbyFieldLevels = 3

var parameterlessCall = regexp.MustCompile(`^(?:\(\s*\)\s*=>\s*)?(?:\{\s*)?(?:this\.)?([A-Za-z_$][\w$]*)\(\s*\)\s*;?\s*\}?$`)

// Components whose plain children are the trigger, which shows at all times.
var keepsChildrenShown = regexp.MustCompile(`(?i)(?:popover|tooltip|dropdown)$`)

var unwrittenFieldTypes = map[string]bool{
	"hidden": true, "checkbox": true, "radio": true, "button": true, "submit": true, "reset": true, "file": true,
	"image": true, "range": true, "color": true,
}

func repeatsFieldEnter(element *template.MarkupElement, context *RuleContext) bool {
	function := clickedFunction(element, context.Document)
	if function == "" {
		return false
	}
	lowest := max(0, len(context.Ancestors)-nearbyFieldLevels)
	for level := len(context.Ancestors) - 1; level >= lowest; level-- {
		ancestor := context.Ancestors[level]
		fields := keyedFields(ancestor, context.Ancestors[:level+1:level+1], context)
		if slices.ContainsFunc(fields, func(candidate keyedField) bool {
			return candidate.field != element && !slices.Contains(candidate.path, element) && entersInto(candidate.field, function, context)
		}) {
			return true
		}
	}
	return false
}

func clickedFunction(element *template.MarkupElement, document *template.MarkupDocument) string {
	if name := clickHandlerName(element, document); name != "" {
		return name
	}
	handler := strings.TrimSpace(handlerSource(document, template.AttributeNamed(element, "onclick")))
	if call := parameterlessCall.FindStringSubmatch(handler); call != nil {
		return call[1]
	}
	return ""
}

// keyedField is a text field with a key handler, and the path from the root to its parent.
type keyedField struct {
	field *template.MarkupElement
	path  []*template.MarkupElement
}

type keyedFieldsKey struct{ parent *template.MarkupElement }

// keyedFields are those in the parts that show whenever the parent does. They are read once per parent, so a long list
// of clickable rows does not walk the same subtree once per row.
func keyedFields(parent *template.MarkupElement, path []*template.MarkupElement, context *RuleContext) []keyedField {
	return context.Document.Memo(keyedFieldsKey{parent}, func() any {
		var fields []keyedField
		for _, child := range parent.Children {
			if child.IsConditional {
				continue
			}
			shownComponent := !child.IsIntrinsic && keepsChildrenShown.MatchString(child.TagName)
			if !shownComponent && !isShownWith(child, context.Document) {
				continue
			}
			if hasKeyHandler(child) && isTextField(child, path) {
				fields = append(fields, keyedField{child, path})
			}
			if child.IsIntrinsic || shownComponent {
				fields = append(fields, keyedFields(child, append(path[:len(path):len(path)], child), context)...)
			}
		}
		return fields
	}).([]keyedField)
}

func hasKeyHandler(element *template.MarkupElement) bool {
	return slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		return template.KeyboardHandlerNames.Has(attribute.Name)
	})
}

func isTextField(field *template.MarkupElement, path []*template.MarkupElement) bool {
	if !field.IsIntrinsic || !canDelegateActivation(field, path) {
		return false
	}
	switch field.TagName {
	case "textarea":
		return true
	case "input":
		kind, _ := template.StaticAttributeText(field, "type")
		return !unwrittenFieldTypes[strings.ToLower(kind)]
	}
	return isEditingHost(field, path)
}

func entersInto(field *template.MarkupElement, function string, context *RuleContext) bool {
	document := context.Document
	name := regexp.QuoteMeta(function)
	return slices.ContainsFunc(field.Attributes, func(attribute *template.MarkupAttribute) bool {
		if !template.KeyboardHandlerNames.Has(attribute.Name) {
			return false
		}
		// `@keyup.enter="save"` and `(keydown.enter)="save()"`; a modifier that asks for another key fails the match.
		enterEvent := regexp.MustCompile(`^(?:(?:@|v-on:)key(?:down|up|press)(?:\.native)?\.enter(?:\.(?:prevent|stop|exact|native))*|` +
			`\(key(?:down|up|press)\.enter\))\s*=\s*"\s*(?:this\.)?` + name + `(?:\(\s*(?:\$event)?\s*\))?\s*;?\s*"`)
		if enterEvent.MatchString(template.TextFrom(document, attribute.Line, attribute.Column)) {
			return true
		}
		handler := strings.TrimSpace(handlerSource(document, attribute))
		if named := namedHandler.FindStringSubmatch(handler); named != nil {
			handler = handlerBody(context, named[1])
		}
		return callsOnEnter(handler, name)
	})
}

var negatedModifier = `!\s*[\w$.]*(?:shiftKey|ctrlKey|metaKey|altKey|isComposing)`

// Holding no modifier and not composing text is what a plain press of Enter is, so these are not conditions.
var plainPressTest = regexp.MustCompile(`\s*&&\s*` + negatedModifier + `|` + negatedModifier + `\s*&&\s*`)

// What may stand between the comparison and the call: the end of the test and further Enter cases.
var unconditionalStep = regexp.MustCompile(`^(?:\s*:|\s*case\s*['"]\w+['"]\s*:|\s*\)|\s*\{|\s*&&?|\s*[\w$]+\.(?:preventDefault|stopPropagation)\(\))*\s*$`)

var joinedBefore = regexp.MustCompile(`&&\s*\(?\s*(?:[\w$]+\??\.)*$`)
var earlierGuard = regexp.MustCompile(`\bif\s*\(([^{}]*)\)\s*\{?\s*return\b`)
var keyPressTest = regexp.MustCompile(`(?i)key|code|composing`)

// callsOnEnter: the key handler compares with Enter and reaches the call with no condition and no way out.
func callsOnEnter(body, name string) bool {
	body = plainPressTest.ReplaceAllString(body, "")
	call := regexp.MustCompile(`(?:case\s*|(?:key|code)\s*===?\s*)['"]Enter['"]((?:[^;}]|case\s*['"]\w+['"]\s*:)*?)(?:^|[^\w$.]|\bthis\.)` +
		name + `\(\s*(?:e|ev|evt|event)?\s*\)`)
	found := call.FindStringSubmatchIndex(body)
	if found == nil || !unconditionalStep.MatchString(body[found[2]:found[3]]) {
		return false
	}
	before := body[:found[0]]
	return !joinedBefore.MatchString(before) && !slices.ContainsFunc(earlierGuard.FindAllStringSubmatch(before, -1), func(guard []string) bool {
		return !keyPressTest.MatchString(guard[1])
	})
}
