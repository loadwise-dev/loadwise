package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// redundantClick says why a click only repeats what the keyboard already does through something the file shows, "" when
// no such thing shows.
func redundantClick(element *template.MarkupElement, context *RuleContext) string {
	switch {
	case fillsRenderProp(element, context.Document):
		return "The element is handed to a component as what it renders, and that component adds the role, focus and keys."
	case clicksTrigger(element, context):
		return "The handler only clicks a button or link in the same component, which keyboard users can reach."
	case reactsToOwnAreaOnly(element, context):
		return "The handler reacts only to clicks on the element's own empty area."
	case closesAfterControls(element, context):
		return "The element holds only buttons and links, and a click on it closes the menu they are in. Their keyboard activation reaches it too."
	case repeatsNearbyLink(element, context):
		return "The handler goes where a link in the same item already leads."
	case submitsItsForm(element, context):
		return "The form around the element runs the same function on submit, and the keyboard submits that form."
	case focusesItself(element, context):
		return "The handler only focuses the element itself, which the Tab key already does."
	case flipsInnerCheckbox(element, context):
		return "The checkbox inside runs the same function when it changes, and it answers the Space key."
	case focusesField(element, context):
		return "The handler only moves focus to a field, which the Tab key already does."
	case focusesTabStop(element, context):
		return "The handler only moves focus, which the Tab key already does."
	}
	if reason := repeatedByKeys(element, context); reason != "" {
		return reason
	}
	if reason := dismissesLayer(element, context); reason != "" {
		return reason
	}
	return keyedElsewhere(element, context)
}

var renderProp = regexp.MustCompile(`\srender=\{\s*\(?\s*$`)

// These show something while the pointer or focus is on the element, and leave a click to the element itself.
var hoverComponent = regexp.MustCompile(`<[\w$.]*(?:Tooltip|HoverCard|PreviewCard)[\w$.]*\s[^<]*$`)

// The room `render={(` and its line break take before the element.
const renderPropLead = 60

// fillsRenderProp accepts `<Command render={<div onClick={...} />} focusable>`: libraries that take the element this
// way merge their own role, tabIndex and key handlers into it.
func fillsRenderProp(element *template.MarkupElement, document *template.MarkupDocument) bool {
	if !element.IsConditional || !isScriptFile(document.File) {
		return false
	}
	before := len(document.Text) - len(template.TextFrom(document, element.Line, element.Column))
	lead := document.Text[max(before-renderPropLead, 0):before]
	return renderProp.MatchString(lead) && !hoverComponent.MatchString(lead)
}

var triggerClick = regexp.MustCompile(`(?:this\.)?(?:\$refs\.)?([A-Za-z_$][\w$]*)(?:\.current|\.value|\.nativeElement|\(\))?\??\.click\(\)`)
var triggerName = regexp.MustCompile(`(?:Button|Btn|Trigger|Link|Checkbox|Switch|Radio|-button|-btn|-link|-checkbox|-switch)$`)

// Statements before the click that only decide whether it applies.
var decidingCalls = map[string]bool{
	"if": true, "closest": true, "contains": true, "matches": true, "includes": true, "click": true, "getSelection": true,
	"containsNode": true, "stopPropagation": true, "preventDefault": true, "useCallback": true, "querySelector": true,
	"toString": true, "getElementById": true,
}

// clicksTrigger accepts a row or card whose handler, after deciding whether it applies, only clicks a control the file
// renders with a ref: that control is the keyboard's way to the same action.
func clicksTrigger(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	facts := factsOf(document, handlerSource(document, template.AttributeNamed(element, "onclick")))
	clicks := triggerClick.FindAllStringSubmatch(facts.body, -1)
	if len(clicks) != 1 {
		return false
	}
	name := clicks[0][1]
	for _, call := range functionCall.FindAllStringSubmatch(functionHeader.ReplaceAllString(facts.body, ""), -1) {
		if !decidingCalls[call[1]] && call[1] != name {
			return false
		}
	}
	reference := regexp.MustCompile(`\s(?:ref|bind:this)\s*=\s*[{"']?\s*` + regexp.QuoteMeta(name) + `\s*[}"']?[\s/>]|\s#` + regexp.QuoteMeta(name) + `[\s=/>]`)
	return slices.ContainsFunc(template.WalkElements(document.Roots), func(control *template.MarkupElement) bool {
		if control == element || !isButtonOrLink(control) && !triggerName.MatchString(control.TagName) && !keyboardInput(control) {
			return false
		}
		if template.HasAttribute(control, "inert") || hiddenByClass(control) || styleMayHide(control) || template.IsStaticValue(control, "tabindex", "-1") {
			return false
		}
		// The tag's own text ends where its first child starts, and a nested tag's ref is not its own.
		return reference.MatchString(ownTag(control, document))
	})
}

// keyboardInput leaves out the file input, which stylesheets often remove from the page and from the Tab order.
func keyboardInput(control *template.MarkupElement) bool {
	kind, _ := template.StaticAttributeText(control, "type")
	return control.TagName == "input" && (kind == "checkbox" || kind == "radio")
}

// The most of a tag that is read to find its ref, which follows a few attributes at most.
const longestTag = 600

func ownTag(element *template.MarkupElement, document *template.MarkupDocument) string {
	source := template.TextFrom(document, element.Line, element.Column)
	source = source[:min(len(source), longestTag)]
	if len(source) > 1 {
		if next := strings.IndexByte(source[1:], '<'); next >= 0 {
			source = source[:next+1]
		}
	}
	return source
}

var ownAreaReturn = regexp.MustCompile(`\{\s*(?:[\w$]+\.(?:stopPropagation|preventDefault)\(\)\s*;?\s*)*if\s*\(\s*(?:[\w$.]+\.target\s*!==?\s*[\w$.]+\.currentTarget|[\w$.]+\.currentTarget\s*!==?\s*[\w$.]+\.target|!\s*is\w*(?:Background|Backdrop|Outside|Blank|Empty)\w*\([\w$]*\))\s*\)\s*(?:\{\s*)?return\b`)

var memoizedCallback = regexp.MustCompile(`^\s*(?:(?:const|let)\s+[\w$]+\s*=\s*)?(?:(?:React\.)?useCallback\(\s*)?`)

// The whole handler is one branch for a click on the element itself.
var ownAreaBranch = regexp.MustCompile(`^\s*(?:async\s+)?(?:\([^()]*\)|[\w$]+)\s*=>\s*\{\s*if\s*\(\s*(?:[\w$]+\.currentTarget\s*===?\s*[\w$]+\.target|[\w$]+\.target\s*===?\s*[\w$]+\.currentTarget)\s*\)\s*\{[^{}]*\}\s*(?:\}.*)?$`)

// reactsToOwnAreaOnly accepts a container that leaves its handler at once unless the click landed on its own background.
func reactsToOwnAreaOnly(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	click := template.AttributeNamed(element, "onclick")
	// A comment above the check is not a statement before it.
	body := memoizedCallback.ReplaceAllString(comment.ReplaceAllString(factsOf(document, handlerSource(document, click)).body, ""), "")
	return (len(element.Children) > 0 || !element.HasOnlyElementChildren) &&
		(ownAreaReturn.MatchString(body) || ownAreaBranch.MatchString(body))
}

// closesAfterControls accepts the list around menu buttons that closes the menu once one of them is used.
func closesAfterControls(element *template.MarkupElement, context *RuleContext) bool {
	ancestors := append(context.Ancestors[:len(context.Ancestors):len(context.Ancestors)], element)
	handler := handlerSource(context.Document, template.AttributeNamed(element, "onclick"))
	return !closesOnlyByPointer(element, context) && handlerCalls(handler) != "" && holdsOnlyControls(element, ancestors, context.Document) &&
		closesSomething(handler, context, false)
}

// closesOnlyByPointer: a layer over the screen also closes on its blank area, which none of the controls in it
// repeats, so the keyboard needs Escape.
func closesOnlyByPointer(element *template.MarkupElement, context *RuleContext) bool {
	return coversScreen(element) && !handlesEscape(context.Document)
}

func holdsOnlyControls(parent *template.MarkupElement, ancestors []*template.MarkupElement, document *template.MarkupDocument) bool {
	return startsWithChild(parent, document) && !rendersOtherContent(parent, document) && !slices.ContainsFunc(parent.Children, func(child *template.MarkupElement) bool {
		if child.TagName == "button" || child.TagName == "a" {
			return !isReachableControl(child, ancestors)
		}
		if !child.IsIntrinsic {
			return !isLinkList(child)
		}
		return template.HasAttribute(child, "onclick") ||
			!holdsOnlyControls(child, append(ancestors[:len(ancestors):len(ancestors)], child), document)
	})
}

var labelComponent = regexp.MustCompile(`(?:Divider|Separator|Header|Subheader)$`)

// isLinkList accepts a component that is a link by its destination, only separates or labels links, or holds several of those.
// One link in a component can be part of a sentence that the component writes.
func isLinkList(component *template.MarkupElement) bool {
	if template.HasAttribute(component, "onclick") || template.IsStaticValue(component, "tabindex", "-1") {
		return false
	}
	if template.HasAttribute(component, "to") || template.HasAttribute(component, "href") || labelComponent.MatchString(component.TagName) {
		return true
	}
	return len(component.Children) > 1 && !slices.ContainsFunc(component.Children, func(child *template.MarkupElement) bool {
		return child.IsIntrinsic || !isLinkList(child)
	})
}

// repeatsNearbyLink looks for the link in the list item or component around the element. It stops at the first part that
// a loop or condition renders, because the same name means something else outside it.
func repeatsNearbyLink(element *template.MarkupElement, context *RuleContext) bool {
	if element.IsConditional || !isScriptFile(context.Document.File) {
		return false
	}
	body := factsOf(context.Document, handlerSource(context.Document, template.AttributeNamed(element, "onclick"))).body
	if !navigationStart.MatchString(body) {
		return false
	}
	for depth := len(context.Ancestors) - 1; depth >= 0; depth-- {
		around := *context.Ancestors[depth]
		around.Children = slices.DeleteFunc(slices.Clone(around.Children), func(child *template.MarkupElement) bool { return child.IsConditional })
		if repeatsOwnLink(&around, body, context.Document) {
			return true
		}
		if around.IsConditional {
			return false
		}
	}
	return false
}

var ownFocus = regexp.MustCompile(`^(?:\$el|this|(?:\$event|[\w$]+)\.currentTarget)\.focus\(\)$`)
var oneParameter = regexp.MustCompile(`^\(?\s*[\w$]+\s*\)?\s*=>\s*`)

func focusesItself(element *template.MarkupElement, context *RuleContext) bool {
	handler := strings.TrimSpace(handlerSource(context.Document, template.AttributeNamed(element, "onclick")))
	return IsKnownTabStop(element, context.Ancestors) && ownFocus.MatchString(strings.TrimSuffix(oneParameter.ReplaceAllString(handler, ""), ";"))
}

var flippingCall = regexp.MustCompile(`^([\w$.]+)\(!\s*[\w$.]+\)$`)
var checkboxComponent = regexp.MustCompile(`(?:Checkbox|Switch)$`)

// flipsInnerCheckbox accepts `onClick={() => set(!on)}` around `<Checkbox onChange={set} />`.
func flipsInnerCheckbox(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	flip := flippingCall.FindStringSubmatch(handlerCalls(handlerSource(document, template.AttributeNamed(element, "onclick"))))
	return flip != nil && slices.ContainsFunc(element.Children, func(control *template.MarkupElement) bool {
		change := template.AttributeNamed(control, "onchange")
		return change != nil && checkboxComponent.MatchString(control.TagName) && !control.IsConditional && !control.HasSpreadAttributes &&
			!template.HasAttribute(control, "tabindex") && !template.HasAttribute(control, "disabled") && !template.HasAttribute(control, "inert") &&
			!hiddenByClass(control) && !styleMayHide(control) && strings.TrimSpace(handlerSource(document, change)) == flip[1]
	})
}

var focusedField = regexp.MustCompile(`(?i)(?:input|textarea|field|search|select|combobox)[\w$]*(?:\??\.current|\??\.value|\??\.nativeElement|\(\))?\??(?:\.commands|\.view)?\??\.focus\(`)

// startsWithChild reports that nothing but markup stands between the element's own tag and its first child.
func startsWithChild(parent *template.MarkupElement, document *template.MarkupDocument) bool {
	if len(parent.Children) == 0 {
		return false
	}
	from := template.TextFrom(document, parent.Line, parent.Column)
	lead := from[:max(len(from)-len(template.TextFrom(document, parent.Children[0].Line, parent.Children[0].Column)), 0)]
	return blankLead.MatchString(lead)
}

var blankLead = regexp.MustCompile(`(?s)>\s*(?:<!--.*-->\s*|\{[^<>]*)?$`)

var changesState = regexp.MustCompile(`(?:^|[;{}\n]|=>)\s*[\w$.]+\s*(?:[+\-*/|&?]|\?\?|\|\||&&)?=[^=>]`)
var openingCall = regexp.MustCompile(`^(?:open|show|activate)[A-Z]?\w*$|^set\w*(?:Open|Focused|Active|Visible|Editing)$`)

// focusesField accepts a wrapper whose handler only focuses a field by its name, or also opens what that field opens
// itself when it receives focus.
func focusesField(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	facts := factsOf(document, handlerSource(document, template.AttributeNamed(element, "onclick")))
	if !focusedField.MatchString(facts.body) || len(element.Children) == 0 && element.HasOnlyElementChildren {
		return false
	}
	if facts.onlyFocus {
		// A field the file does show has already been judged, and Tab may not reach it.
		return !slices.ContainsFunc(template.WalkElements(element.Children), func(child *template.MarkupElement) bool {
			return child.IsIntrinsic && textFieldName.MatchString(child.TagName)
		})
	}
	if changesState.MatchString(facts.body) {
		return false
	}
	var others []string
	for _, call := range functionCall.FindAllStringSubmatch(functionHeader.ReplaceAllString(facts.body, ""), -1) {
		switch {
		case focusCall.MatchString(call[1]) || neutralCalls[call[1]]:
		case openingCall.MatchString(call[1]):
			others = append(others, call[1])
		default:
			return false
		}
	}
	return !slices.ContainsFunc(others, func(name string) bool {
		return !slices.ContainsFunc(template.WalkElements(element.Children), func(field *template.MarkupElement) bool {
			focus := template.AttributeNamed(field, "onfocus")
			return textFieldName.MatchString(field.TagName) && focus != nil &&
				strings.Contains(handlerSource(document, focus)+namedBody(context, handlerSource(document, focus)), name)
		})
	})
}

// customButtonAlternative covers an element with role="button", which reads as a control of its own: only a real button
// inside it or a backdrop that closes something makes its missing keys harmless.
func customButtonAlternative(element *template.MarkupElement, context *RuleContext) string {
	ancestors := append(context.Ancestors[:len(context.Ancestors):len(context.Ancestors)], element)
	if holdsOwnedControl(element, ancestors, isNamedButton(context)) && !skipsButtonClicks(element, context) {
		return "The wrapper holds a button without a handler of its own, whose keyboard activation reaches the wrapper."
	}
	if isEmptyLayer(element, context.Document) {
		return dismissesLayer(element, context)
	}
	if focusesField(element, context) {
		return "The handler only moves focus to a field, which the Tab key already does."
	}
	return repeatedAction(element, strings.TrimSpace(handlerSource(context.Document, template.AttributeNamed(element, "onclick"))), context)
}
