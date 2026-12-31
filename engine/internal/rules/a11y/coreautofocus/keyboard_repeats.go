package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// repeatedByKeys says why the keyboard already runs the click through a key handler or a control the other checks do
// not follow, "" when neither shows.
func repeatedByKeys(element *template.MarkupElement, context *RuleContext) string {
	document := context.Document
	handler := handlerSource(document, template.AttributeNamed(element, "onclick"))
	ancestors := append(context.Ancestors[:len(context.Ancestors):len(context.Ancestors)], element)
	switch {
	case namedStop.MatchString(strings.TrimSpace(handler)) || stopsSometimes(factsOf(document, handler).body) ||
		stopsSometimes(declaredName.ReplaceAllString(onlyBody(context, clickHandlerName(element, document)), "")):
		return "The handler only keeps the click from travelling further."
	case dropsSelection(element, handler, document):
		return "The handler only clears the selection made in the content it surrounds."
	case hidesHoverHelp(element, handler):
		return "The handler only closes what hovering or focusing the element shows."
	case isMenuItemBody(element, context):
		return "Headless UI's menu item passes keyboard activation on to this element as a click."
	case choosesByEnter(element, context):
		return "A key listener in this file moves along these rows with the arrow keys and runs the same function on Enter. Check that it is active whenever the list shows."
	case pickedByCursor(element, handler, context):
		return "The arrow keys move the highlight that marks these rows, and Enter or the handle the list exposes runs the same function for the highlighted one."
	case repeatsShortcut(element, handler, context):
		return "A key listener for the whole page makes the same call. Check that it is active whenever the element shows."
	case delegatesInEditor(element, handler, context):
		return "The element is editable, so Tab reaches it and it is announced as a text field; the click only serves what is inside."
	case repeatsFieldEnter(element, context):
		return "Pressing Enter in a text field next to the element runs the same function."
	case answeredByParent(element, context):
		return "The Tab stop directly around the element has a key handler of its own. Check that it runs the same action."
	// React Aria's TooltipTrigger only connects the two parts and renders nothing itself.
	case !usesReactAria(document) &&
		holdsOwnedControl(element, ancestors, rendersTrigger):
		return "The trigger inside the element renders a button, whose keyboard activation reaches the element."
	case panelRepeats(element, handler, context):
		return "A button in the panel inside runs the same function."
	case focusRuns(element, handler, context):
		return "Focus runs the same action, and Tab reaches the element or what it holds."
	case closesAroundContent(element, handler, context):
		return "The wrapper only closes the overlay after something inside it was used. Keyboard activation of its content reaches it too."
	case disabledInline(element, document):
		return lintDirectiveReason
	case explainedKeyboardPath(element, document):
		return "The comment above the element says how keyboard users reach this action. Check that it still holds."
	}
	return ""
}

type reactAriaKey struct{}

func usesReactAria(document *template.MarkupDocument) bool {
	return document.Memo(reactAriaKey{}, func() any {
		return strings.Contains(document.Text, `"react-aria-components"`) || strings.Contains(document.Text, `'react-aria-components'`)
	}).(bool)
}

var namedStop = regexp.MustCompile(`^(?:\(?\s*([\w$]+)\s*(?::[^()=]*)?\)?\s*=>\s*)?(?:this\.)?(?:stop|prevent)(?:Event)?(?:Prop|Propagation|Bubbling|Bubble)(?:\(\s*[\w$]*\s*\))?\s*;?$`)

// The name of a function that only answers yes or no.
var question = regexp.MustCompile(`^(?:is|has|can)[A-Z]`)

// The start of a function, method or class field, up to its parameters.
var declaredName = regexp.MustCompile(`^\s*(?:(?:public|protected|private|async|export|function|const|let)\s+)*[\w$]+\s*(?:=\s*)?`)

// stopsSometimes accepts a handler that decides whether to stop the click and does nothing else.
func stopsSometimes(body string) bool {
	body = functionHeader.ReplaceAllString(localDeclaration.ReplaceAllString(comment.ReplaceAllString(body, ""), ""), "")
	body = strings.ReplaceAll(body, "!(", "(")
	return stopsOnlyEvents(body) && !strings.Contains(body, "++") && !strings.Contains(body, "--") && !assignment.MatchString(strings.ReplaceAll(body, "=>", "")) &&
		!slices.ContainsFunc(functionCall.FindAllStringSubmatch(body, -1), func(call []string) bool { return !neutralCalls[call[1]] && !question.MatchString(call[1]) }) &&
		!otherReference.MatchString(strings.ReplaceAll(body, "undefined", ""))
}

var stoppedObject = regexp.MustCompile(`(?:([\w$.?]+)\.)?\bstopPropagation\b`)
var receivedEvent = regexp.MustCompile(`\(\s*([A-Za-z_$][\w$]*)\b[^()]*\)\s*(?::\s*\w+\s*)?(?:=>|\{)|([A-Za-z_$][\w$]*)\s*=>`)

// stopsOnlyEvents: every stopPropagation belongs to the event the function receives. Another object's method of that
// name can do anything, while a plain `stopPropagation(event)` says what it does.
func stopsOnlyEvents(body string) bool {
	events := []string{"$event", "event"}
	for _, parameter := range receivedEvent.FindAllStringSubmatch(body, -1) {
		events = append(events, parameter[1]+parameter[2])
	}
	stops := stoppedObject.FindAllStringSubmatch(body, -1)
	return len(stops) > 0 && !slices.ContainsFunc(stops, func(stop []string) bool {
		return stop[1] != "" && !slices.Contains(events, strings.TrimSuffix(strings.TrimSuffix(stop[1], "?"), ".nativeEvent"))
	})
}

// `on ? save : (e) => e.stopPropagation()` still names a function that runs.
var otherReference = regexp.MustCompile(`\?\s*[\w$.]+\s*:\s*\(|\)\s*\}?\s*:\s*[\w$.]+\s*\}?\s*$`)

var dropsSelected = regexp.MustCompile(`^(?:[\w$]+\.)*(?:un|de)select\w*\(\)$`)

func dropsSelection(element *template.MarkupElement, handler string, document *template.MarkupDocument) bool {
	return layoutTags[element.TagName] && (dropsSelected.MatchString(handlerCalls(handler)) || emptiesState(declaredBody(document, handler))) &&
		slices.ContainsFunc(element.Children, func(child *template.MarkupElement) bool { return !child.IsIntrinsic || len(child.Children) > 0 })
}

var emptyingCall = regexp.MustCompile(`^(?i:\$?[\w$.]*(?:select|focus|active|editing)[\w$.]*)\((?:undefined|null|\[\]|''|"")?\);?$`)

// emptiesState accepts a declared function whose every statement empties what is selected or being edited.
func emptiesState(body string) bool {
	head := ownBody.FindString(body)
	if head == "" {
		return false
	}
	statements := topLevelStatements(comment.ReplaceAllString(body[len(head):], ""))
	return len(statements) > 0 && !slices.ContainsFunc(statements, func(statement string) bool { return !emptyingCall.MatchString(statement) })
}

// hidesHoverHelp accepts the trigger of a tooltip, which shows on focus too and closes on a click.
func hidesHoverHelp(element *template.MarkupElement, handler string) bool {
	return template.HasAttribute(element, "onfocus") && hasAnyAttribute(element, []string{"onmouseenter", "onmouseover"}) &&
		hidingFunction.MatchString(strings.TrimSpace(handler))
}

var hidingFunction = regexp.MustCompile(`^(?:\(\s*\)\s*=>\s*)?(?:close|hide)\w*(?:\(\s*\))?$`)

// answeredByParent accepts the only clickable part of a Tab stop whose key handler comes from the component's owner. A
// handler the file declares has already been compared with the click.
func answeredByParent(element *template.MarkupElement, context *RuleContext) bool {
	if len(context.Ancestors) == 0 {
		return false
	}
	parent := context.Ancestors[len(context.Ancestors)-1]
	fromOwner := slices.ContainsFunc(parent.Attributes, func(attribute *template.MarkupAttribute) bool {
		name := namedHandler.FindStringSubmatch(strings.TrimPrefix(strings.TrimSpace(handlerSource(context.Document, attribute)), "props."))
		return template.KeyboardHandlerNames.Has(attribute.Name) && name != nil && handlerBody(context, name[1]) == ""
	})
	return fromOwner && parent.IsIntrinsic && IsKnownTabStop(parent, nil) && !template.HasAttribute(parent, "onclick") &&
		!slices.ContainsFunc(parent.Children, func(child *template.MarkupElement) bool {
			return child != element && template.HasAttribute(child, "onclick")
		})
}

var triggerComponent = regexp.MustCompile(`(?:Tooltip|Popover|Dialog|Drawer|Sheet|DropdownMenu|Menu|Select|Collapsible|Accordion)\.?Trigger$`)

// rendersTrigger accepts the trigger parts of Radix, Base UI and the kits made from them, which are buttons unless
// they are told to use their child instead.
func rendersTrigger(control *template.MarkupElement) bool {
	return triggerComponent.MatchString(control.TagName) && !hasAnyAttribute(control, []string{"aschild", "as", "render", "as-child", ":as-child"})
}

// panelRepeats accepts the area around a panel that keeps its own clicks and holds a button for the same function.
// Text beside the panel makes the element more than an area to click away on, such as a row with a cell of buttons, unless
// it is a caption on a layer over the whole screen.
func panelRepeats(element *template.MarkupElement, handler string, context *RuleContext) bool {
	document := context.Document
	calls := handlerCalls(handler)
	if calls == "" || !holdsPanel(element, document) {
		return false
	}
	besidePanel := func(child *template.MarkupElement) bool {
		return !isPanel(child, document) && holdsText(child, document)
	}
	if !coversScreen(element) && slices.ContainsFunc(throughProviders(element.Children), besidePanel) ||
		!isScriptFile(document.File) && dependsOnTheElement(element, &clickAction{calls: calls}, context) {
		return false
	}
	return holdsOperable(element, context.Ancestors, context, func(control *template.MarkupElement, path []*template.MarkupElement) bool {
		click := template.AttributeNamed(control, "onclick")
		if !isButton(control) || click == nil || template.IsStaticValue(control, "tabindex", "-1") || handlerCalls(handlerSource(document, click)) != calls {
			return false
		}
		// `pick(item)` in a list inside the panel is about another item.
		_, shown := renderedParts(element, control, context.Ancestors, path, context)
		return !slices.ContainsFunc(shown.loopNames, func(name string) bool { return usesName(calls, name) })
	})
}

// holdsOperable leaves out what a class, a style, an attribute or a closed component hides.
func holdsOperable(element *template.MarkupElement, path []*template.MarkupElement, context *RuleContext, accepts func(control *template.MarkupElement, path []*template.MarkupElement) bool) bool {
	inside := append(path[:len(path):len(path)], element)
	return slices.ContainsFunc(element.Children, func(child *template.MarkupElement) bool {
		return isShownWith(withoutComputedStyle(child), context.Document) && (accepts(child, inside) && isOperable(child, inside, context) ||
			!isClosedPart(child) && holdsOperable(child, inside, context, accepts))
	})
}

func focusRuns(element *template.MarkupElement, handler string, context *RuleContext) bool {
	document := context.Document
	focus, tabindex := template.AttributeNamed(element, "onfocus"), template.AttributeNamed(element, "tabindex")
	// Focus entering anything inside the element raises focusin on the element itself.
	if entered := template.AttributeNamed(element, "onfocusin"); entered != nil && handler != "" && handlerSource(document, entered) == handler &&
		receivesFocus(element, context) {
		return true
	}
	if focus == nil || tabindex == nil || strings.HasPrefix(strings.TrimSpace(tabindex.Value.Text), "-") {
		return false
	}
	focusing, calls := handlerSource(document, focus), handlerCalls(handler)
	return handler != "" && focusing == handler || calls != "" && calls == handlerCalls(focusing)
}

// receivesFocus: the element is a Tab stop or always shows one inside.
func receivesFocus(element *template.MarkupElement, context *RuleContext) bool {
	isTabStop := func(part *template.MarkupElement, path []*template.MarkupElement) bool {
		if template.HasAttribute(part, "tabindex") && !TabbableControls[part.TagName] {
			return IsKnownTabStop(part, path)
		}
		return (TabbableControls[part.TagName] || isButtonOrLink(part)) && !template.IsStaticValue(part, "type", "hidden") && canDelegateActivation(part, path)
	}
	return template.HasAttribute(element, "tabindex") && isTabStop(element, context.Ancestors) ||
		rendersInside(element, context.Ancestors, context.Document, isTabStop)
}

var passedContent = regexp.MustCompile(`^\s*(?:\{\s*(?:(?:this\.)?props\.)?children\s*\}|<slot\s*/>|<slot>\s*</slot>|<ng-content\s*/>|<ng-content>\s*</ng-content>)\s*</`)

// closesAroundContent accepts a wrapper that holds nothing but what its owner passes in.
func closesAroundContent(element *template.MarkupElement, handler string, context *RuleContext) bool {
	source := template.TextFrom(context.Document, element.Line, element.Column)
	end := contentStart(source)
	return end > 0 && passedContent.MatchString(source[end:]) && closerPassedOn.MatchString(strings.TrimPrefix(strings.TrimSpace(handler), "props.")) &&
		!switchedOn.MatchString(handler)
}

// contentStart is the position after the `>` that ends the opening tag at the start of the source, 0 when it is not
// found within the length of a tag.
func contentStart(source string) int {
	depth, quote := 0, byte(0)
	for index := range min(len(source), longestTag) {
		switch character := source[index]; {
		case quote != 0:
			if character == quote {
				quote = 0
			}
		case character == '"' || character == '\'' || character == '`':
			quote = character
		case character == '{':
			depth++
		case character == '}':
			depth--
		case character == '>' && depth == 0:
			return index + 1
		}
	}
	return 0
}

var disableLine = regexp.MustCompile(`(?:eslint|oxlint)-disable-line\b([^\n]*)`)

func disabledInline(element *template.MarkupElement, document *template.MarkupDocument) bool {
	source := template.TextFrom(document, element.Line, element.Column)
	directive := disableLine.FindStringSubmatch(source[:contentStart(source)])
	return directive != nil && clickKeyLintRules.Test(directive[1])
}

var commentLine = regexp.MustCompile(`^\s*(?://|/\*|\*|\{\s*/\*|<!--)|(?:\*/\s*\}?|-->)\s*$`)
var namesKeyboardPath = regexp.MustCompile(`(?i)\bkeyboard\b|\bsemantic (?:control|button|link|action)|\breal (?:anchor|button|link)|\b(?:pointer|mouse)[- ](?:only )?(?:convenience|shortcut|users)`)
var admitsProblem = regexp.MustCompile(`(?i)\b(?:cannot|can['’]?t|unable|never|on-?screen|virtual) |\btodo\b|\bfixme\b|\bhack\b|not (?:yet )?(?:accessible|reachable|supported|possible)|(?:no|without|lacks|missing|add|needs?) (?:a )?keyboard|inaccessible`)

// The most lines of a comment that are read.
const longestComment = 8

// explainedKeyboardPath accepts an element whose author wrote down, right above it, how the keyboard does the same.
func explainedKeyboardPath(element *template.MarkupElement, document *template.MarkupDocument) bool {
	lines := template.Lines(document)
	note, inside := "", false
	for index := min(element.Line-2, len(lines)-1); index >= max(element.Line-2-longestComment, 0); index-- {
		line := strings.TrimSpace(lines[index])
		opens := strings.Contains(line, "/*") || strings.Contains(line, "<!--")
		closes := strings.Contains(line, "*/") || strings.Contains(line, "-->")
		if !inside && !commentLine.MatchString(line) {
			break
		}
		inside = (inside || closes) && !opens
		note = line + " " + note
	}
	return namesKeyboardPath.MatchString(note) && !admitsProblem.MatchString(note)
}
