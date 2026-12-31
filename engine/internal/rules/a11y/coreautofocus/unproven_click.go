package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// unprovenClick covers clicks that no other check explained but whose element is not shown to be the control: the
// keyboard may reach the action through content the element holds, or the element only reacts to what happens in it.
func unprovenClick(element *template.MarkupElement, context *RuleContext) string {
	document := context.Document
	handler := strings.TrimSpace(handlerSource(document, template.AttributeNamed(element, "onclick")))
	name := handlerNameOf(handler)
	content := writtenContent(element, document)
	callerContent := onlyCallersContent.MatchString(content)
	transparent := drawsNothing(element, document)
	closes := closesSomething(handler, context, false)
	switch {
	case callerContent && transparent && !isOwnersHandler(handler, document):
		return "The element only wraps content its caller supplies. Check whether that content is a control, whose keyboard activation reaches the wrapper."
	case holdsButtonSlot(content) && !skipsButtonClicks(element, context):
		return "The element only wraps a button: the one its caller supplies or the one written here. Its keyboard activation reaches the wrapper."
	case transparent && rendersCallersTrigger(content, document) && !skipsButtonClicks(element, context):
		return "The element only wraps the trigger its caller supplies. Check whether that trigger is a control, whose keyboard activation reaches the wrapper."
	case transparent && isCallersTrigger(content, document):
		return "The element only wraps the trigger its caller supplies. Check whether that trigger is a control, whose keyboard activation reaches the wrapper."
	case closes && callerContent:
		return "The element closes an overlay after its content is used. Check whether that content is a link or button, whose keyboard activation reaches it."
	case closes && !closesOnlyByPointer(element, context) && !parametersMatter(handler) && controlsFill(element, context):
		return "The element closes an overlay after one of the links or buttons in it is used. Their keyboard activation reaches it too."
	case closes && closesWithDialog(handler, context) && !smallControlName.MatchString(ownNames(element, document)):
		return "The dialog around the element receives the same closing function, so Escape closes it too."
	case callerContent && isNamedOverlay(ownNames(element, document)) && isOwnersHandler(handler, document):
		return "This component is an overlay around its caller's content that hands the click to its owner. Check that the owner offers Escape or a close button."
	case rootOfLayerComponent(element, handler, context):
		return "This component is a backdrop that hands the click to its owner. Check that the owner offers Escape or a close button."
	case forwardingName.MatchString(name):
		return "The handler's name says it passes the click on to another control. Check that the keyboard reaches that control."
	case outsideClick.MatchString(name):
		if outsideDismissalNeedsKeys(element, handler, context) {
			return ""
		}
		return "The handler's name says it reacts to a click outside of something. Check that Escape or a button does the same."
	case closes && namesLayer(element, document) && !smallControlName.MatchString(ownNames(element, document)) && !showsText(element, document):
		return "The element looks like the backdrop of an overlay. Check that the overlay also closes with Escape or a button."
	case closes && namesNotice(element, document):
		return "Clicking the message only dismisses it. Check that it also goes away by itself or has a close button."
	case hasAnyAttribute(element, rawHtmlAttributes) && passesEvent.MatchString(handler) && !readsTarget.MatchString(handler) && name == "":
		return "The handler receives the click on injected HTML, so it can serve the links inside, which keyboard users reach."
	case name != "" && handlerOnlyStops(context, name):
		return "The handler only keeps the click from travelling further."
	// A selection name alone cannot account for other statements in a handler. Leave those to sameCallControl.
	case singleSelection(handler, document) && holdsChoice(element, handler+namedBody(context, handler), context):
		return "The element holds a checkbox or switch, and the click appears to change the same selection."
	case wrapsPageLink(element, handler, document):
		return "The element holds nothing but a link into the same page, whose keyboard activation reaches the element."
	case holdsUnhandledButton(element, document) && !skipsButtonClicks(element, context):
		return "The element holds a button without a handler of its own, whose keyboard activation reaches the element."
	case leadsWhereLinkLeads(element, handler, context):
		return "A link inside the element names the same destination as the click."
	case repeatsFocusHandler(element, handler, context):
		return "A field inside runs the same function when it receives focus, which the Tab key gives it."
	case followsOwnersHighlight(element, handler, context):
		return "The suggestion row is told when it is the current one and scrolls into view then, so its owner moves that highlight, normally with arrow keys from the text field. Check that the owner does."
	}
	return repeatedAction(element, handler, context)
}

func handlerOnlyStops(context *RuleContext, name string) bool {
	body := handlerBody(context, name)
	return body != "" && factsOf(context.Document, body).onlyStops
}

type singleSelectionKey struct{ handler string }

// Rows can share a handler while differing in whether a choice is reachable.
func singleSelection(handler string, document *template.MarkupDocument) bool {
	return document.Memo(singleSelectionKey{handler}, func() any {
		return selectsRow(selectorArguments.ReplaceAllString(handler, "$1()")) && len(topLevelStatements(handler)) == 1
	}).(bool)
}

// The whole content is what a caller passes in: children, a slot, projected content or a render callback.
var onlyCallersContent = regexp.MustCompile(`^(?s:\{\s*(?:(?:this\.)?props\.)?children\s*\}|\{\s*(?:(?:this\.)?props\.)?render\w*\(.*\)\s*\}|` +
	`\{@render\s+[\w$.]+(?:\?\.)?\([^{}]*\)\s*\}|<slot(?:\s[^<>]*)?(?:/>|>\s*</slot>)|<ng-content(?:\s[^<>]*)?(?:/>|>\s*</ng-content>))$`)

const triggerNames = `(?:trigger|triggerElement|activator|opener)`

var onlyTrigger = regexp.MustCompile(`^\{\s*((?:this\.)?props\.)?(` + triggerNames + `)\s*\}$`)
var triggerIsElement = regexp.MustCompile(`\b` + triggerNames + `\??\s*:\s*(?:React\.)?(?:ReactNode|ReactElement|ReactChild|JSX\.Element)\b`)
var triggerIsText = regexp.MustCompile(`\b` + triggerNames + `(?:\??\s*:\s*(?:PropTypes\.)?string\b|\s*=\s*['"\x60])`)

// isCallersTrigger accepts `{props.trigger}`, and `{trigger}` when the file takes it from its caller as an element. The
// same name can also hold a translated text or an item of a list, such as the trigger of an automation.
func isCallersTrigger(content string, document *template.MarkupDocument) bool {
	trigger := onlyTrigger.FindStringSubmatch(content)
	if trigger == nil || !isScriptFile(document.File) || triggerIsText.MatchString(document.Text) {
		return false
	}
	return trigger[1] != "" || triggerIsElement.MatchString(document.Text) && isReceived(trigger[2], document)
}

// writtenContent is the source between the element's tags, without comments; "" when the closing tag is not found.
func writtenContent(element *template.MarkupElement, document *template.MarkupDocument) string {
	source := template.TextFrom(document, element.Line, element.Column)
	start, end := contentBounds(source, element.TagName)
	return strings.TrimSpace(comment.ReplaceAllString(source[start:end], ""))
}

// contentBounds are the offsets between the tags of the element the source starts with, both 0 when it has no closing tag.
func contentBounds(source, tagName string) (int, int) {
	start := contentStart(source)
	if start == 0 || strings.HasSuffix(source[:start], "/>") {
		return 0, 0
	}
	depth := 1
	for position := start; position < len(source); {
		next := strings.IndexByte(source[position:], '<')
		if next < 0 {
			return 0, 0
		}
		position += next
		tag, closing := strings.CutPrefix(source[position+1:], "/")
		if rest, same := strings.CutPrefix(tag, tagName); same && (rest == "" || !isNameByte(rest[0]) && rest[0] != '-') {
			if !closing {
				depth++
			} else if depth--; depth == 0 {
				return start, position
			}
		}
		position++
	}
	return 0, 0
}

var backdropName = regexp.MustCompile(`(?i)backdrop|overlay|scrim|\bmask\b|click-?(?:away|outside)|(?:^|[\s_-])shade\b`)
var outsideClick = regexp.MustCompile(`(?i)click\w*(?:outside|backdrop|overlay|away)|(?:outside|backdrop|overlay)\w*click`)
var clearsFlag = regexp.MustCompile(`^[^{}]*\{\s*(?:this\.)?([\w$]+(?:\.[\w$]+)*(?:\s*=\s*false|\.(?:next|emit)\(\s*false\s*\)))\s*;?\s*\}?\s*;?\s*$`)

// A local handler that sets or publishes false can be the only way to dismiss
// a panel. Besides a control that calls the handler, look for Escape and
// controls that make the same change directly in the template.
func outsideDismissalNeedsKeys(element *template.MarkupElement, handler string, context *RuleContext) bool {
	document := context.Document
	if !isEmptyLayer(element, document) || runsNothing(element, handler, document) {
		return false
	}
	action := clearsFlag.FindStringSubmatch(namedBody(context, handler))
	if action == nil || escapeCloses(context, closingOf(handler, context)) {
		return false
	}
	offers := keyboardOffers(document)[handlerCalls(action[1])]
	return !slices.ContainsFunc(offers, func(offer *keyboardOffer) bool {
		return offer.reachable && offer.guard == "" && offer.rendersBeside(context.Ancestors, document)
	})
}

var noticeName = regexp.MustCompile(`(?i)toast|snack-?bar|notification|(?:^|[\s_-])alert\b`)

var forwardingName = regexp.MustCompile(`^(?:forward|delegate|proxy)[A-Z]`)
var transparentClass = regexp.MustCompile(`(?i)trigger|^(?:contents|inline-block|inline-flex|inline|flex|block|w-full| )+$`)

// A style that only sizes and places the element leaves it invisible.
var onlyPlaces = regexp.MustCompile(`^[{\s]*(?:['"]?(?:(?:min|max)-?)?(?:width|height|display|position|flex|margin|text-?align)(?:-?(?:left|right|top|bottom|grow|shrink))?['"]?\s*:\s*[^;:,]+[;,]?\s*)+\}?$`)

// drawsNothing: a wrapper without a look of its own leaves the control to its content. A styled one is the control.
func drawsNothing(element *template.MarkupElement, document *template.MarkupDocument) bool {
	if style := template.AttributeNamed(element, "style"); style != nil && !onlyPlaces.MatchString(template.WrittenValue(document, style)) {
		return false
	}
	if !template.HasAttribute(element, "class") {
		return true
	}
	class, written := template.StaticAttributeText(element, "class")
	return written && transparentClass.MatchString(class)
}

// wrapsPageLink accepts an item around a single link into the same page, such as a tab: the link's own activation
// reaches the item. A link that leads away is another action than the click.
func wrapsPageLink(element *template.MarkupElement, handler string, document *template.MarkupDocument) bool {
	if len(element.Children) != 1 || element.Children[0].TagName != "a" || navigates.MatchString(handler) {
		return false
	}
	link := element.Children[0]
	content := writtenContent(element, document)
	destination := strings.Trim(template.WrittenValue(document, template.AttributeNamed(link, "href")), "{}\"'`")
	return strings.HasPrefix(content, "<a") && strings.HasSuffix(content, "</a>") && len(destination) > 1 && destination[0] == '#' &&
		!hasAnyAttribute(link, []string{"onclick", "tabindex"})
}

var calledFirst = regexp.MustCompile(`^[\w$]+`)

// parametersMatter: a default value can run something else, and a parameter named like the called function replaces it.
func parametersMatter(handler string) bool {
	parameters, body, arrow := strings.Cut(handler, "=>")
	if !arrow {
		return false
	}
	called := calledFirst.FindString(strings.TrimLeft(body, " {\r\n\t"))
	return strings.Contains(parameters, "=") || called != "" && mentionsName(parameters, called)
}

// controlsFill: every part of the element is or holds a button or link, so a click on anything else means nothing.
func controlsFill(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	content := writtenContent(element, document)
	if content == "" || !strings.ContainsAny(content[:1], "<{") || !strings.ContainsAny(content[len(content)-1:], ">}") {
		return false
	}
	ancestors := append(slices.Clone(context.Ancestors), element)
	return len(element.Children) > 0 && !rendersOtherContent(element, document) &&
		!slices.ContainsFunc(element.Children, func(child *template.MarkupElement) bool { return !holdsUsableControl(child, ancestors) })
}

func holdsUsableControl(element *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	if isUsableControl(element) && !disabledByFieldset(ancestors) {
		return true
	}
	inside := append(slices.Clone(ancestors), element)
	return slices.ContainsFunc(element.Children, func(child *template.MarkupElement) bool { return holdsUsableControl(child, inside) })
}

// An expression with something to render; Svelte's blocks and a written space render nothing themselves.
var renderedExpression = regexp.MustCompile(`\{\s*[^\s{}#/:@"'][^{}]*\}`)

// rendersOtherContent: an expression between the child elements can draw anything, so the children are not all there is.
func rendersOtherContent(element *template.MarkupElement, document *template.MarkupDocument) bool {
	source := template.TextFrom(document, element.Line, element.Column)
	position, end := contentBounds(source, element.TagName)
	for _, child := range element.Children {
		childSource := template.TextFrom(document, child.Line, child.Column)
		start := len(source) - len(childSource)
		if start < position || start > end {
			continue
		}
		if renderedExpression.MatchString(comment.ReplaceAllString(source[position:start], "")) {
			return true
		}
		_, childEnd := contentBounds(childSource, child.TagName)
		position = start + max(childEnd, contentStart(childSource))
	}
	return position < end && renderedExpression.MatchString(comment.ReplaceAllString(source[position:end], ""))
}

func isUsableControl(element *template.MarkupElement) bool {
	return isButtonOrLink(element) && !template.IsPossiblyHidden(element) && !styleMayHide(element) &&
		!hasAnyAttribute(element, []string{"disabled", "aria-disabled", "hidden", "inert", "tabindex"})
}

// closesWithDialog looks for a dialog component around the element that is handed the same closing function.
func closesWithDialog(handler string, context *RuleContext) bool {
	calls := handlerCalls(handler)
	return calls != "" && slices.ContainsFunc(context.Ancestors, func(ancestor *template.MarkupElement) bool {
		return overlayComponent.MatchString(ancestor.TagName) && slices.ContainsFunc(ancestor.Attributes, func(attribute *template.MarkupAttribute) bool {
			return strings.HasPrefix(attribute.Name, "on") && handlerCalls(handlerSource(context.Document, attribute)) == calls
		})
	})
}

// rootOfLayerComponent accepts the only element of a file named after a backdrop, when its owner decides what a click does.
func rootOfLayerComponent(element *template.MarkupElement, handler string, context *RuleContext) bool {
	document := context.Document
	return len(context.Ancestors) == 0 && len(document.Roots) == 1 && isEmptyLayer(element, document) &&
		backdropName.MatchString(tspath.GetBaseFileName(tspath.NormalizeSlashes(document.File))) && isOwnersHandler(handler, document)
}

func namesLayer(element *template.MarkupElement, document *template.MarkupDocument) bool {
	return backdropName.MatchString(ownNames(element, document))
}

// A utility that only colours or blurs the element, such as `backdrop-blur` or `bg-overlay`.
var paintUtility = regexp.MustCompile(`(?:[\w-]+:)*(?:bg|text|border|ring|shadow|fill)-[\w/[\].-]*`)

// isNamedOverlay leaves out utilities and controls that share the words, such as `overlay-button`.
func isNamedOverlay(names string) bool {
	names = paintUtility.ReplaceAllString(layerUtility.ReplaceAllString(names, " "), " ")
	return backdropName.MatchString(names) && !smallControlName.MatchString(names)
}

func showsText(element *template.MarkupElement, document *template.MarkupDocument) bool {
	return len(element.Children) == 0 && !element.HasOnlyElementChildren && !writtenEmpty(element, document) || element.StaticText != nil && strings.TrimSpace(*element.StaticText) != ""
}

func namesNotice(element *template.MarkupElement, document *template.MarkupDocument) bool {
	return noticeName.MatchString(ownNames(element, document))
}

func ownNames(element *template.MarkupElement, document *template.MarkupDocument) string {
	var names []string
	for _, name := range []string{"class", "id"} {
		if attribute := template.AttributeNamed(element, name); attribute != nil {
			names = append(names, attribute.Value.Text, template.WrittenValue(document, attribute))
		}
	}
	return strings.Join(names, " ")
}

var passesEvent = regexp.MustCompile(`\(\s*\$event\s*\)|^\(?\s*(?:e|ev|evt|event)\b[^=]*=>`)
var selectionName = regexp.MustCompile(`(?i)(?:toggle|select|check)\w*\s*(?:\(|$)|\bchecked\s*=|(?:selected|checked)\w*\s*=`)

// Rows also expand, open or lead somewhere, which a checkbox in them does not do.
var disclosureName = regexp.MustCompile(`(?i)expand|collaps|open|visib|show|drawer|menu|details|accordion`)
var choiceName = regexp.MustCompile(`(?:Checkbox|CheckBox|Radio|RadioButton|Switch|-checkbox|-radio|-radio-button|-switch|-slide-toggle)$`)

// Checking out and checking in are errands of their own, not the state of a checkbox.
var checkOutOrIn = regexp.MustCompile(`[cC]heck_?(?:[oO]ut|[iI]n)([^a-z]|$)`)

func changesSelection(handler string) bool {
	return selectionName.MatchString(checkOutOrIn.ReplaceAllString(handler, "$1"))
}

func selectsRow(handler string) bool {
	return changesSelection(handler) && !disclosureName.MatchString(handler) && !navigates.MatchString(handler)
}

// Selector lists such as `closest("button, details")` name tags, not what the click does.
var selectorArguments = regexp.MustCompile(`\b(closest|matches)(?:\?\.)?(?:<[^<>()]*>)?\(\s*(?:'[^'()]*'|"[^"()]*")\s*\)`)

// holdsChoice looks for a checkbox, radio button or switch, native or a component by its usual name.
func holdsChoice(element *template.MarkupElement, action string, context *RuleContext) bool {
	ancestors := context.Ancestors
	if disabledByFieldset(append(ancestors[:len(ancestors):len(ancestors)], element)) {
		return false
	}
	document := context.Document
	cutOff := keptFromElement(element, document)
	return slices.ContainsFunc(template.WalkElements(element.Children), func(child *template.MarkupElement) bool {
		return (choiceName.MatchString(child.TagName) || keyboardInput(child) || isChoiceField(child)) &&
			!cutOff[child] && !onlyDrawsChoice(child, document) &&
			!template.HasAttribute(withoutSharedDisabled(child, action, document), "disabled") &&
			!outOfKeyboardReach(child, document) && !clicksElsewhere(child, document) &&
			shownWithTheClick(child, element, action, document) && !choosesAnotherItem(child, action, document)
	})
}

// keptFromElement lists what sits under a wrapper that stops the click and reports to a function the element does not
// call, such as the settings toggles of a row. Operating one of those is another action than clicking the element.
func keptFromElement(element *template.MarkupElement, document *template.MarkupDocument) map[*template.MarkupElement]bool {
	action := calledFirst.FindString(handlerCalls(handlerSource(document, template.AttributeNamed(element, "onclick"))))
	cutOff := map[*template.MarkupElement]bool{}
	var visit func([]*template.MarkupElement, bool)
	visit = func(children []*template.MarkupElement, stopped bool) {
		for _, child := range children {
			if stopped {
				cutOff[child] = !slices.ContainsFunc(child.Attributes, func(attribute *template.MarkupAttribute) bool {
					return action != "" && mentionsName(handlerSource(document, attribute), action)
				})
			}
			click := template.AttributeNamed(child, "onclick")
			visit(child.Children, stopped || click != nil && click.NonActivating)
		}
	}
	visit(element.Children, false)
	return cutOff
}

// What a component needs in order to be operated: a control, a role, a handler or props it passes on.
var operableMarkup = regexp.MustCompile(`<(?:input|button|label|select)\b|<[\w.]*(?:Checkbox|CheckBox|Radio|Switch|Button)\b|\brole=|\btabIndex\b|\bon[A-Z]\w*=|\{\s*\.\.\.`)

type drawnChoiceKey struct{ component string }

// onlyDrawsChoice: a component of this file that is named like a checkbox and renders nothing operable is a picture of
// the state. Its body is read up to the closing brace at the start of a line.
func onlyDrawsChoice(choice *template.MarkupElement, document *template.MarkupDocument) bool {
	if choice.IsIntrinsic || !isScriptFile(document.File) {
		return false
	}
	// Every row of a list asks about the same component.
	return document.Memo(drawnChoiceKey{choice.TagName}, func() any {
		declared := regexp.MustCompile(`(?m)^(?:export\s+)?function\s+` + regexp.QuoteMeta(choice.TagName) + `\s*\(`).FindStringIndex(document.Text)
		if declared == nil {
			return false
		}
		body, _, closed := strings.Cut(document.Text[declared[0]:], "\n}")
		return closed && !operableMarkup.MatchString(body)
	}).(bool)
}

// A plain v-model is read as a value.
var choiceState = []string{"checked", "modelvalue", "value"}

// isChoiceField accepts a general form component told to be a checkbox, such as `<FormControl type="checkbox">`. Only
// one that is given a state is a control: `<FieldIcon type="checkbox">` is a picture.
func isChoiceField(field *template.MarkupElement) bool {
	return !field.IsIntrinsic && hasAnyAttribute(field, choiceState) && (template.IsStaticValue(field, "type", "checkbox") || template.IsStaticValue(field, "type", "radio"))
}

// outOfKeyboardReach: rows often draw a checkbox only to show their state.
func outOfKeyboardReach(choice *template.MarkupElement, document *template.MarkupDocument) bool {
	order := template.AttributeNamed(choice, "tabindex")
	if order != nil && order.Value.Kind == template.MarkupValueStatic && !hasNonnegativeTabindex(order.Value.Text) {
		return true
	}
	return strings.Contains(template.WrittenValue(document, order), "-1") ||
		displayNoneClass.MatchString(ownNames(choice, document)) || template.IsPossiblyHidden(choice)
}

var displayNoneClass = regexp.MustCompile(`(?:^|[\s"'])hidden(?:$|[\s"'])`)

// clicksElsewhere is true for a choice that says it does something other than selecting.
func clicksElsewhere(choice *template.MarkupElement, document *template.MarkupDocument) bool {
	reportsChange := false
	for _, attribute := range choice.Attributes {
		change := changeEvent.MatchString(attribute.Name) && !doesNothing.MatchString(strings.TrimSpace(handlerSource(document, attribute)))
		if (change || strings.HasPrefix(attribute.Name, "onupdate:")) && !changesSelection(handlerSource(document, attribute)) {
			return true
		}
		reportsChange = reportsChange || change
	}
	// A choice that keeps its click to itself reports the change through its own event.
	click := template.AttributeNamed(choice, "onclick")
	return click != nil && !reportsChange && !changesSelection(handlerSource(document, click))
}

// React asks for a change handler on a controlled checkbox, so one that leaves the work to the row gets an empty one.
var doesNothing = regexp.MustCompile(`^\([^()]*\)\s*=>\s*(?:\{\s*\}|null|undefined|void 0)$`)

var changeEvent = regexp.MustCompile(`^on(?:checked|value)?change$`)

// holdsUnhandledButton accepts a named button that renders whenever the element does and has nothing to do on its own:
// letting the click reach the element is the only use it can have.
func holdsUnhandledButton(element *template.MarkupElement, document *template.MarkupDocument) bool {
	if !slices.ContainsFunc(template.WalkElements(element.Children), func(child *template.MarkupElement) bool {
		return isUnhandledButton(child, element, false, document)
	}) {
		return false
	}
	alone := withoutOuterBlocks(element, document)
	return alone != nil && offersUnhandledButton(alone, alone, false, document)
}

// offersUnhandledButton searches the parts that nothing in the element can leave out.
func offersUnhandledButton(part, element *template.MarkupElement, inForm bool, document *template.MarkupDocument) bool {
	return slices.ContainsFunc(part.Children, func(child *template.MarkupElement) bool {
		return !child.IsConditional && !template.IsPossiblyHidden(child) && !hiddenAtEveryWidth(child) && (isUnhandledButton(child, element, inForm, document) ||
			offersUnhandledButton(child, element, inForm || child.TagName == "form", document))
	})
}

func isUnhandledButton(button, element *template.MarkupElement, inForm bool, document *template.MarkupDocument) bool {
	return (button.TagName == "button" || plainButtonName.MatchString(button.TagName)) &&
		!button.HasSpreadAttributes && !writtenEmpty(button, document) &&
		!hasAnyAttribute(button, []string{"href", "to", "routerlink", "tabindex"}) && turnedOffTogether(button, element, document) &&
		!hasAnyAttribute(button, declaredActions) && !submitsForm(button, inForm) &&
		!slices.ContainsFunc(button.Attributes, func(attribute *template.MarkupAttribute) bool { return strings.HasPrefix(attribute.Name, "on") }) &&
		!opensOverlay(button, element)
}

// turnedOffTogether: a button that can be disabled only stands in for the element when the same state also turns the
// element's click off. Otherwise the click may be there to explain why the button is disabled.
func turnedOffTogether(button, element *template.MarkupElement, document *template.MarkupDocument) bool {
	disabled := template.AttributeNamed(button, "disabled")
	if disabled == nil {
		return true
	}
	action := handlerSource(document, template.AttributeNamed(element, "onclick"))
	if !template.HasAttribute(withoutSharedDisabled(button, action, document), "disabled") {
		return true
	}
	flag := disabledFlag.FindString(strings.TrimSpace(template.WrittenValue(document, disabled)))
	class := strings.Join(strings.Fields(template.WrittenValue(document, template.AttributeNamed(element, "class"))), " ")
	return flag != "" && regexp.MustCompile(`(?:^|[^\w$.!])`+regexp.QuoteMeta(flag)+` (?:\?|&&) ["'`+"`]"+`pointer-events-none\b`).MatchString(class)
}

// Attributes that make a button open, close or submit something without a handler.
var declaredActions = []string{"data-bs-toggle", "data-toggle", "data-bs-dismiss", "data-dismiss", "popovertarget", "commandfor", "form"}

// submitsForm: a button in a form of the element submits it unless its type says otherwise.
func submitsForm(button *template.MarkupElement, inForm bool) bool {
	return template.IsStaticValue(button, "type", "submit") || template.IsStaticValue(button, "htmltype", "submit") ||
		inForm && !template.IsStaticValue(button, "type", "button") && !template.IsStaticValue(button, "htmltype", "button")
}

type withoutOuterBlocksKey struct{ element *template.MarkupElement }

// withoutOuterBlocks returns the element with only its own conditions. A Svelte or Angular block marks everything in it
// conditional, however deep, so there the element is read again without the blocks around it, once for all checks.
func withoutOuterBlocks(element *template.MarkupElement, document *template.MarkupDocument) *template.MarkupElement {
	dialect := template.DialectAngular
	switch {
	case !element.IsConditional:
		return element
	case hasFileSuffix(document.File, ".svelte"):
		dialect = template.DialectSvelte
	case !hasFileSuffix(document.File, ".html") && !hasFileSuffix(document.File, ".ts"):
		return element
	}
	return document.Memo(withoutOuterBlocksKey{element}, func() any { return readAlone(element, document, dialect) }).(*template.MarkupElement)
}

// readAlone parses the source up to the element's closing tag as a text of its own, because the parser measures the
// lines of the whole text it is given. That closing tag may only stand in a comment or a string, so a result with other
// parts than the element has is dropped and the rest of the file is read instead.
func readAlone(element *template.MarkupElement, document *template.MarkupDocument, dialect template.TemplateDialect) *template.MarkupElement {
	source := template.TextFrom(document, element.Line, element.Column)
	if end := closingTagEnd(source, element.TagName); end > 0 {
		roots := template.TemplateDocument(document.File, source[:end], dialect, nil).Roots
		if len(roots) > 0 && len(template.WalkElements(roots[0].Children)) == len(template.WalkElements(element.Children)) {
			moveTo(element.Line, element.Column, roots[:1])
			return roots[0]
		}
	}
	start := len(document.Text) - len(source)
	roots := template.TemplateDocument(document.File, document.Text, dialect, &template.TemplateDocumentOptions{Start: start}).Roots
	// Positions in an inline template with escapes can point past the element.
	if len(roots) == 0 {
		return nil
	}
	return roots[0]
}

func closingTagEnd(source, tagName string) int {
	_, closing := contentBounds(source, tagName)
	if closing == 0 {
		return 0
	}
	if delimiter := strings.IndexByte(source[closing:], '>'); delimiter >= 0 {
		return closing + delimiter + 1
	}
	return 0
}

// moveTo turns positions in a piece of the file into positions in the file, where the piece starts at the line and column.
func moveTo(line, column int, pieces []*template.MarkupElement) {
	move := func(ownLine, ownColumn *int) {
		if *ownLine == 1 {
			*ownColumn += column - 1
		}
		*ownLine += line - 1
	}
	for _, element := range template.WalkElements(pieces) {
		move(&element.Line, &element.Column)
		for _, attribute := range element.Attributes {
			move(&attribute.Line, &attribute.Column)
		}
	}
}

// opensOverlay: a menu or popover trigger around the button gives it an action of its own.
func opensOverlay(button, element *template.MarkupElement) bool {
	var search func(*template.MarkupElement, bool) bool
	search = func(parent *template.MarkupElement, insideOverlay bool) bool {
		for _, child := range parent.Children {
			if child == button {
				return insideOverlay
			}
			if search(child, insideOverlay || (!child.IsIntrinsic || child.TagName == "slot") && !tooltipName.MatchString(child.TagName)) {
				return true
			}
		}
		return false
	}
	return search(element, false)
}

var navigates = regexp.MustCompile(`(?i)\b(?:navigate\w*|push|replace|go_?to\w*|open\w*|visit\w*|redirect\w*|assign)\s*\(|location(?:\.href)?\s*=`)

// leadsWhereLinkLeads accepts a card or row that does nothing but navigate to the very address of a link in it. An
// address that only shares a record with the link, such as its edit page, is another destination.
func leadsWhereLinkLeads(element *template.MarkupElement, handler string, context *RuleContext) bool {
	document := context.Document
	isRouteLink := func(part *template.MarkupElement) bool {
		return !isButton(part) && isButtonOrLink(part) || isLinkButton(part, context)
	}
	if !slices.ContainsFunc(template.WalkElements(element.Children), isRouteLink) {
		return false
	}
	destination := onlyDestination(ownStatements(handler, context))
	if destination == "" {
		return false
	}
	alone := withoutOuterBlocks(element, document)
	return alone != nil && rendersInside(alone, context.Ancestors, document, func(link *template.MarkupElement, path []*template.MarkupElement) bool {
		return isRouteLink(link) && !link.HasSpreadAttributes && !hasAnyAttribute(link, changesDestination) && canDelegateActivation(link, path) &&
			computedDestination(link, document) == destination
	})
}

// What makes a link do more, or lead elsewhere, than its address says.
var changesDestination = []string{"onclick", "state", "search", "query", "queryparams", "fragment"}

// computedDestination is the address of a link whose address depends on the record, "" for any other.
func computedDestination(link *template.MarkupElement, document *template.MarkupDocument) string {
	for _, name := range []string{"href", "to", "routerlink"} {
		if destination := template.AttributeNamed(link, name); destination != nil {
			target := template.WrittenValue(document, destination)
			if destination.Value.Kind == template.MarkupValueDynamic || strings.Contains(target, "{{") {
				return normalizedAddress(target)
			}
			return ""
		}
	}
	return ""
}

var onlyNavigates = regexp.MustCompile(`^(?:(?:return|void|await)\s+)*(?:[\w$]+\??\.)*(?i:navigate\w*|push|replace|go_?to\w*|open\w*|visit\w*|redirect\w*|assign)\((?s:(.*))\)$|` +
	`^(?:window\.)?location(?:\.href)?\s*=\s*([^=].*)$`)

// onlyDestination is the address the only statement navigates to, "" when there is anything else to it: another
// statement, a condition, or an argument such as a router's state or query.
func onlyDestination(statements []string) string {
	if len(statements) != 1 {
		return ""
	}
	navigation := onlyNavigates.FindStringSubmatch(statements[0])
	if navigation == nil || len(splitOutsideBrackets(navigation[1], ")")) > 1 {
		return ""
	}
	arguments := splitOutsideBrackets(navigation[1]+navigation[2], ",")
	// `window.open(address, '_blank')` only says where to show the page.
	if slices.ContainsFunc(arguments[1:], func(argument string) bool { return !stringLiteral.MatchString(strings.TrimSpace(argument)) }) {
		return ""
	}
	return normalizedAddress(arguments[0])
}

var stringLiteral = regexp.MustCompile("^(?:'[^']*'|\"[^\"]*\"|`[^`]*`)$")

// Addresses and values between braces, which markup writes without quotes.
var writtenAddress = regexp.MustCompile(`^(?:[/#.{]|https?:)`)
var addressNoise = strings.NewReplacer("${", "{", "{{", "{", "}}", "}", "?.", ".", " ", "", "\t", "", "\r", "", "\n", "")

// normalizedAddress writes `/orders/${order.id}`, '/orders/' + order.id and /orders/{{ order.id }} one way.
func normalizedAddress(written string) string {
	var address strings.Builder
	for _, part := range splitOutsideBrackets(written, "+") {
		switch part = strings.TrimSpace(part); {
		case stringLiteral.MatchString(part):
			address.WriteString(part[1 : len(part)-1])
		case part == "" || writtenAddress.MatchString(part):
			address.WriteString(part)
		default:
			address.WriteString("{" + part + "}")
		}
	}
	return strings.TrimSuffix(addressNoise.Replace(address.String()), "/")
}
