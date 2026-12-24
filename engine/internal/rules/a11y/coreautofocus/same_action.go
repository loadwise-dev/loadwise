package coreautofocus

import (
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

var arrowHead = regexp.MustCompile(`^(?:async\s+)?(?:\(([^()]*)\)|([\w$]+))\s*=>\s*`)
var reference = regexp.MustCompile(`^[A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)*$`)
var callStatement = regexp.MustCompile(`^\$?[A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)*(?:\.)?\((?s).*\)$`)
var assignStatement = regexp.MustCompile(`^[A-Za-z_$][\w$.]*\s*=\s*[^=>]`)
var eventOnlyStatement = regexp.MustCompile(`^(?:[\w$]+\.(?:nativeEvent\.)?(?:stopPropagation|stopImmediatePropagation|preventDefault)\(\)|return)$`)

// Which modifier key is held is the same question for every element the click can land on.
var heldModifier = regexp.MustCompile(`(?:\$?[A-Za-z_][\w$]*)\.((?:shift|ctrl|meta|alt)Key)\b`)

// `off ? undefined : save`, `on ? save : undefined` and `on && save` run save or nothing.
var onlyWhile = regexp.MustCompile(`^!?[\w$.]+\s*(?:\?\s*(?:undefined|null)\s*:\s*([\w$.]+)|\?\s*([\w$.]+)\s*:\s*(?:undefined|null)|&&\s*([\w$.]+))$`)

// `if (event.target.closest("a, button")) return` leaves the click to a control inside; the rest runs as written.
var innerControlGuard = regexp.MustCompile(`^if\s*\(\s*\(*[\w$]+\.target\b[^;{}]*\.closest\([^()]*\)\s*\)\s*(?:return;?|\{\s*return;?\s*\})$`)

// handlerCalls is what a click handler does, written one way for `save`, `() => save()` and
// `(e) => { e.stopPropagation(); save() }`, so two handlers compare by what they call. It is "" when the handler does
// anything else or passes on its own event, which would act on a different element.
func handlerCalls(handler string) string {
	handler = strings.ReplaceAll(strings.TrimSpace(handler), "?.", ".")
	if either := onlyWhile.FindStringSubmatch(handler); either != nil {
		handler = either[1] + either[2] + either[3]
	}
	if reference.MatchString(handler) {
		return handler + "()"
	}
	parameters := []string{"$event"}
	if head := arrowHead.FindStringSubmatch(handler); head != nil {
		handler = handler[len(head[0]):]
		for _, parameter := range strings.Split(head[1]+head[2], ",") {
			name, _, _ := strings.Cut(strings.TrimSpace(parameter), ":")
			name = strings.TrimSpace(name)
			// Destructuring, rest and default parameters can do work of their own.
			if name != "" && !identifier.MatchString(name) {
				return ""
			}
			if name != "" {
				parameters = append(parameters, name)
			}
		}
		if strings.HasPrefix(handler, "{") && strings.HasSuffix(handler, "}") {
			handler = handler[1 : len(handler)-1]
		}
	}
	var calls []string
	for _, statement := range topLevelStatements(handler) {
		statement = strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(statement, "return "), "void "), "await ")
		if eventOnlyStatement.MatchString(statement) || innerControlGuard.MatchString(statement) {
			continue
		}
		statement = heldModifier.ReplaceAllString(statement, "$$held.$1")
		if !callStatement.MatchString(statement) && !assignStatement.MatchString(statement) {
			return ""
		}
		if slices.ContainsFunc(parameters, func(name string) bool { return mentionsName(statement, name) }) {
			return ""
		}
		calls = append(calls, strings.Join(strings.Fields(statement), " "))
	}
	return strings.Join(calls, ";")
}

func mentionsName(statement, name string) bool {
	for start := 0; ; {
		found := strings.Index(statement[start:], name)
		if found < 0 {
			return false
		}
		first, end := start+found, start+found+len(name)
		if (first == 0 || !isNameByte(statement[first-1]) && statement[first-1] != '.') &&
			(end == len(statement) || !isNameByte(statement[end])) {
			return true
		}
		start = end
	}
}

func isNameByte(character byte) bool {
	return character == '_' || character == '$' || character >= '0' && character <= '9' ||
		character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
}

// topLevelStatements splits at the `;` and line breaks that stand outside every bracket and string.
func topLevelStatements(body string) []string {
	var statements []string
	for _, part := range splitOutsideBrackets(body, ";\n") {
		if statement := strings.TrimSpace(part); statement != "" {
			statements = append(statements, statement)
		}
	}
	return statements
}

// splitOutsideBrackets cuts the code at the separators that stand outside every bracket and string.
func splitOutsideBrackets(code, separators string) []string {
	var parts []string
	depth, start, quote := 0, 0, byte(0)
	for index := 0; index < len(code); index++ {
		character := code[index]
		switch {
		case quote != 0:
			if character == '\\' {
				index++
			} else if character == quote {
				quote = 0
			}
		case depth == 0 && strings.IndexByte(separators, character) >= 0:
			parts = append(parts, code[start:index])
			start = index + 1
		case strings.IndexByte("'\"`", character) >= 0:
			quote = character
		case strings.IndexByte("([{", character) >= 0:
			depth++
		case strings.IndexByte(")]}", character) >= 0:
			depth--
		}
	}
	return append(parts, code[start:])
}

// Events a keyboard raises on a native control or on the components that render one.
var keyboardActivationNames = []string{"onclick", "onpress", "onselect"}

var togglingCall = regexp.MustCompile(`!|(?i:toggle)`)

var guardedVueClick = regexp.MustCompile(`^(?:@|v-on:)click(?:\.\w+)*\.(?:ctrl|shift|alt|meta|right|middle|self|once)\b`)

// What opens an overlay cannot be used while that overlay is open.
var overlayTrigger = regexp.MustCompile(`(?:Dialog|Drawer|Sheet|Popover|Dropdown\w*|Menu)\.?Trigger$`)

// isShownWith reports that the control renders whenever the part of the tree holding it does.
func isShownWith(element *template.MarkupElement, document *template.MarkupDocument) bool {
	if overlayTrigger.MatchString(element.TagName) {
		return false
	}
	switch element.TagName {
	case "slot", "dialog", "template":
		return false
	case "details":
		if _, open := template.StaticAttributeText(element, "open"); !open {
			return false
		}
	}
	return !template.IsPossiblyHidden(element) && !styleMayHide(element) && !hiddenByClass(element) &&
		!bindsHiddenClass(element, document) && !template.HasAttribute(element, "inert")
}

// JSX passed to a component as a prop, such as `actions={<Button />}`, is marked conditional although nothing in the
// source guards it.
func isUnguarded(element, parent *template.MarkupElement, inside bool) bool {
	return !element.IsConditional || inside && !element.RendersAsWritten && !parent.IsIntrinsic
}

func isKeyboardControl(control *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	if isReachableControl(control, ancestors) {
		return true
	}
	// Btn-named components and compound menu items such as `Menu.Item` render native controls too.
	return (isButton(control) || strings.HasSuffix(control.TagName, "Menu.Item")) &&
		!control.HasSpreadAttributes && canDelegateActivation(control, ancestors)
}

// repeatsElsewhere accepts a click whose calls a keyboard-reachable control nearby makes too: inside the element, in
// a row or panel around it, or anywhere in the component.
func repeatsElsewhere(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	calls := handlerCalls(handlerSource(document, template.AttributeNamed(element, "onclick")))
	// An overlay that fills its container is judged with the other backdrops, which need more evidence.
	if calls == "" || fillsContainer(element) {
		return false
	}
	handler := handlerSource(document, template.AttributeNamed(element, "onclick"))
	action := handler + declaredBody(document, handler)
	var search func(parent *template.MarkupElement, ancestors []*template.MarkupElement, inside bool) bool
	offers := func(control *template.MarkupElement, ancestors []*template.MarkupElement, inside bool) bool {
		if control == element || !isShownWith(control, document) {
			return false
		}
		if isKeyboardControl(withoutComputedTabindex(withoutSharedDisabled(control, action, document)), ancestors) &&
			slices.ContainsFunc(activationNamesOf(control), func(name string) bool {
				attribute := template.AttributeNamed(control, name)
				if attribute == nil || guardedVueClick.MatchString(template.TextFrom(document, attribute.Line, attribute.Column)) {
					return false
				}
				written := handlerSource(document, attribute)
				// A button inside the element that lets the click bubble would run a toggle twice.
				return handlerCalls(written) == calls && !loopsApart(context, control, ancestors, element, calls) &&
					(!inside || !togglingCall.MatchString(calls) || strings.Contains(written, "stopPropagation") || stopsOwnClick(control, document))
			}) {
			return true
		}
		return search(control, append(ancestors[:len(ancestors):len(ancestors)], control), inside)
	}
	search = func(parent *template.MarkupElement, ancestors []*template.MarkupElement, inside bool) bool {
		for _, child := range parent.Children {
			if isUnguarded(child, parent, inside) && offers(child, ancestors, inside) {
				return true
			}
		}
		return false
	}
	ancestors := context.Ancestors
	if search(element, append(ancestors[:len(ancestors):len(ancestors)], element), true) {
		return true
	}
	for depth := len(ancestors) - 1; depth >= 0; depth-- {
		if search(ancestors[depth], ancestors[:depth+1], false) {
			return true
		}
	}
	// A template is one component, so its other root elements share the handler's scope. JSX roots need not.
	return !isScriptFile(document.File) && slices.ContainsFunc(document.Roots, func(root *template.MarkupElement) bool {
		return !slices.Contains(ancestors, root) && !root.IsConditional && offers(root, nil, false)
	})
}

// Space changes a checkbox or radio button, so its change handler runs from the keyboard too.
func activationNamesOf(control *template.MarkupElement) []string {
	kind, _ := template.StaticAttributeText(control, "type")
	if control.TagName == "input" && (kind == "checkbox" || kind == "radio") {
		return append([]string{"onchange"}, keyboardActivationNames...)
	}
	return keyboardActivationNames
}

// stopsOwnClick: the control keeps its click from the wrapper, so the action its change handler runs runs once.
func stopsOwnClick(control *template.MarkupElement, document *template.MarkupDocument) bool {
	click := template.AttributeNamed(control, "onclick")
	return click != nil && template.HasAttribute(control, "onchange") && eventOnlyStatement.MatchString(strings.TrimPrefix(handlerSource(document, click), "$event => "))
}

// A computed tabindex on a button is a roving Tab stop: the list moves it to the current row.
func withoutComputedTabindex(control *template.MarkupElement) *template.MarkupElement {
	tabindex := template.AttributeNamed(control, "tabindex")
	if !isButton(control) || tabindex == nil || tabindex.Value.Kind != template.MarkupValueDynamic {
		return control
	}
	reachable := *control
	reachable.Attributes = slices.DeleteFunc(slices.Clone(control.Attributes), func(attribute *template.MarkupAttribute) bool {
		return attribute == tabindex
	})
	return &reachable
}

var templateLoop = regexp.MustCompile(`\s(?:v-for|x-for|\*ngFor|ng-repeat)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
var loopSource = regexp.MustCompile(`\s(?:in|of)\s`)
var loopName = regexp.MustCompile(`[A-Za-z_$][\w$]*`)

// loopsApart reports that one of the two elements repeats in a loop the other is outside of, and that the calls use
// what the loop binds: `open(item)` in two lists opens different things. JSX callbacks are already conditional.
func loopsApart(context *RuleContext, control *template.MarkupElement, controlAncestors []*template.MarkupElement, element *template.MarkupElement, calls string) bool {
	if isScriptFile(context.Document.File) {
		return false
	}
	controlPath := append(slices.Clone(controlAncestors), control)
	elementPath := append(slices.Clone(context.Ancestors), element)
	shared := 0
	for shared < min(len(controlPath), len(elementPath)) && controlPath[shared] == elementPath[shared] {
		shared++
	}
	return slices.ContainsFunc(append(controlPath[shared:], elementPath[shared:]...), func(step *template.MarkupElement) bool {
		loop := templateLoop.FindStringSubmatch(angularOpeningTag.FindString(template.TextFrom(context.Document, step.Line, step.Column)))
		if loop == nil {
			return false
		}
		bound := loopSource.Split(loop[1]+loop[2], 2)[0]
		return slices.ContainsFunc(loopName.FindAllString(bound, -1), func(name string) bool { return mentionsName(calls, name) })
	})
}

func isScriptFile(file string) bool {
	return strings.HasSuffix(file, ".tsx") || strings.HasSuffix(file, ".jsx") || strings.HasSuffix(file, ".js") || strings.HasSuffix(file, ".ts")
}

var forwardedClick = regexp.MustCompile(`^(?:this\.)?(?:\$refs\.)?([\w$]+)(?:\.current|\.value|\.nativeElement)?\.click\(\)$`)
var forwardTargets = map[string]bool{"input": true, "select": true, "textarea": true, "button": true}

// forwardsClick accepts a wrapper whose click only clicks a control inside it that the keyboard reaches by itself.
func forwardsClick(element *template.MarkupElement, context *RuleContext, ancestors []*template.MarkupElement) bool {
	document := context.Document
	target := forwardedClick.FindStringSubmatch(handlerCalls(handlerSource(document, template.AttributeNamed(element, "onclick"))))
	if target == nil {
		return false
	}
	name := regexp.QuoteMeta(target[1])
	named := regexp.MustCompile(`\s(?:ref|bind:this)\s*=\s*[{"']?\s*` + name + `\s*[}"']?[\s/>]|\s#` + name + `[\s=/>]`)
	return slices.ContainsFunc(template.WalkElements(element.Children), func(child *template.MarkupElement) bool {
		// Stylesheets often remove a file input from the page, and from the Tab order with it.
		return forwardTargets[child.TagName] && !template.IsStaticValue(child, "type", "file") && !child.IsConditional && !child.HasSpreadAttributes && !hiddenByClass(child) &&
			canDelegateActivation(withoutComputedDisabled(child), ancestors) &&
			named.MatchString(angularOpeningTag.FindString(template.TextFrom(document, child.Line, child.Column)))
	})
}

// A computed `disabled` may be false, and while it is true the click does nothing either.
func withoutComputedDisabled(control *template.MarkupElement) *template.MarkupElement {
	if _, written := template.StaticAttributeText(control, "disabled"); written {
		return control
	}
	enabled := *control
	enabled.Attributes = slices.DeleteFunc(slices.Clone(control.Attributes), func(attribute *template.MarkupAttribute) bool {
		return attribute.Name == "disabled"
	})
	return &enabled
}

var disabledFlag = regexp.MustCompile(`^!?\s*([A-Za-z_$][\w$]*)$`)

// withoutSharedDisabled looks past `disabled={!ready}` when the other handler checks `ready` too: both then work, or do
// nothing, together.
func withoutSharedDisabled(control *template.MarkupElement, action string, document *template.MarkupDocument) *template.MarkupElement {
	disabled := template.AttributeNamed(control, "disabled")
	if disabled == nil || disabled.Value.Kind != template.MarkupValueDynamic {
		return control
	}
	flag := disabledFlag.FindStringSubmatch(strings.TrimSpace(template.WrittenValue(document, disabled)))
	if flag == nil || !regexp.MustCompile(`(?:\bif\s*\(|^)\s*!?\s*`+regexp.QuoteMeta(flag[1])+`\s*(?:\)|\?|&&)`).MatchString(action) {
		return control
	}
	return withoutComputedDisabled(control)
}

// holdsRenderedButton accepts a wrapper around a component that renders a native button of its own: activating that
// button from the keyboard sends the click up to the wrapper.
func holdsRenderedButton(element *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	return holdsOwnedControl(element, ancestors, func(child *template.MarkupElement) bool { return child.RendersNativeButton })
}

var clearsSelection = regexp.MustCompile(`^(?:[\w$]+\.)*(?:(?:set|update)\w*Select\w*\((?:null|undefined|\[\]|''|""|new Set\(\))?\)|(?:clear|deselect|unselect|reset)\w*Select\w*\(\)|deselect\w*\(\))$`)

var layoutTags = map[string]bool{"div": true, "main": true, "section": true}

// onlyClearsSelection accepts the background of a canvas or list: it holds content of its own and a click on it
// only drops what was selected there. A small "clear" control has no such content and is still reported.
func onlyClearsSelection(element *template.MarkupElement, document *template.MarkupDocument) bool {
	return layoutTags[element.TagName] &&
		slices.ContainsFunc(element.Children, func(child *template.MarkupElement) bool { return len(child.Children) > 0 }) &&
		clearsSelection.MatchString(handlerCalls(handlerSource(document, template.AttributeNamed(element, "onclick"))))
}
