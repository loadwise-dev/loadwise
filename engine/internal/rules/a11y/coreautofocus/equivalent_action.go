package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

var vueDismissEvent = regexp.MustCompile(`^\$emit\(\s*['"](?:close|dismiss)['"]\s*\)$`)
var vueDismissClick = regexp.MustCompile(`^(?:@|v-on:)click(?:\.prevent)?\s*=`)
var vueIfFlag = regexp.MustCompile(`^<[\w.-]+\s+v-if\s*=\s*['"]\s*(!?[\w$]+)\s*['"]`)
var dimensionStyle = regexp.MustCompile(`^(?:!?[\w$]+\s*\?\s*null\s*:\s*)?\{\s*(?:width|height|maxWidth|maxHeight)\s*:\s*['"][\d.]+[a-z%]+['"]\s*\}$`)

func vueDismissAction(element *template.MarkupElement, document *template.MarkupDocument) string {
	click := template.AttributeNamed(element, "onclick")
	if click == nil || hasOtherEvent(element, click) || !vueDismissClick.MatchString(template.TextFrom(document, click.Line, click.Column)) {
		return ""
	}
	return strings.TrimSpace(template.WrittenValue(document, click))
}

// Unlike a fixed page overlay, a local backdrop must have a matching control
// in its own container. A different modal's close button cannot dismiss it.
func repeatsBackdropDismissal(layer *template.MarkupElement, context *RuleContext) bool {
	document, ancestors := context.Document, context.Ancestors
	if len(ancestors) == 0 || !hasFileSuffix(document.File, ".vue") || len(layer.Children) > 0 {
		return false
	}
	if !fillsContainer(layer) {
		return false
	}
	action := vueDismissAction(layer, document)
	if !vueDismissEvent.MatchString(action) || !writtenEmpty(layer, document) {
		return false
	}
	flag := vueIfFlag.FindStringSubmatch(template.TextFrom(document, layer.Line, layer.Column))
	if layer.IsConditional && flag == nil {
		return false
	}
	return holdsDismissControl(ancestors, context, layer, action, flag)
}

func fillsContainer(layer *template.MarkupElement) bool {
	classes := layerClasses(layer)
	return classes["absolute"] && (classes["inset-0"] || classes["top-0"] && classes["right-0"] && classes["bottom-0"] && classes["left-0"])
}

var keyListener = regexp.MustCompile(`(?m)^[ \t]*(?:document|window)\.addEventListener\(\s*['"]keydown['"]\s*,\s*([\w$]+)\s*\)`)
var keySwitch = regexp.MustCompile(`^\s*function\s+[\w$]+\(\s*([\w$]+)(?:\s*:\s*KeyboardEvent)?\s*\)\s*\{\s*switch\s*\(\s*([\w$]+)\.key\s*\)\s*\{`)
var escapeCall = regexp.MustCompile(`(?m)^[ \t]*case\s+['"]Escape['"]\s*:\s*(?:[\w$]+\.preventDefault\(\)\s*;?\s*)?([\w$]+)\(\s*\)`)

// An absolute backdrop only fills the viewport when its container does.
// A mention of Escape elsewhere is insufficient: the registered key handler
// must invoke the same action from its Escape case.
func escapeRepeatsBackdrop(layer *template.MarkupElement, context *RuleContext) bool {
	click := template.AttributeNamed(layer, "onclick")
	if click == nil || len(layer.Children) != 0 || len(context.Ancestors) == 0 || !identifier.MatchString(click.HandlerText) || hasOtherEvent(layer, click) {
		return false
	}
	if !fillsContainer(layer) || !coversScreen(context.Ancestors[len(context.Ancestors)-1]) || !writtenEmpty(layer, context.Document) {
		return false
	}
	for _, listener := range keyListener.FindAllStringSubmatch(context.Document.Text, -1) {
		body := declaredBody(context.Document, listener[1])
		header := keySwitch.FindStringSubmatch(body)
		if header == nil || header[1] != header[2] {
			continue
		}
		if action := escapeCall.FindStringSubmatch(body); action != nil && action[1] == click.HandlerText {
			return true
		}
	}
	return false
}

func holdsDismissControl(ancestors []*template.MarkupElement, context *RuleContext, layer *template.MarkupElement, action string, flag []string) bool {
	document := context.Document
	parent := ancestors[len(ancestors)-1]
	for _, child := range parent.Children {
		if child == layer || !child.IsIntrinsic || child.HasSpreadAttributes || template.IsPossiblyHidden(child) || template.HasAttribute(child, "inert") {
			continue
		}
		if hiddenByClass(child) || bindsHiddenClass(child, document) {
			continue
		}
		if child.IsConditional {
			other := vueIfFlag.FindStringSubmatch(template.TextFrom(document, child.Line, child.Column))
			if flag == nil || other == nil || other[1] != flag[1] {
				continue
			}
		}
		if child.TagName == "button" || child.TagName == "a" {
			if vueDismissAction(child, document) == action && independentControl(child, ancestors) &&
				outsideNestedTemplate(document, context.Ancestors[len(context.Ancestors)-1], child) {
				return true
			}
			continue
		}
		if styleMayHide(child) && !dimensionStyle.MatchString(template.WrittenValue(document, template.AttributeNamed(child, "style"))) {
			continue
		}
		if exposesControls(child) &&
			holdsDismissControl(append(ancestors[:len(ancestors):len(ancestors)], child), context, layer, action, flag) {
			return true
		}
	}
	return false
}

// Vue and Angular flatten template wrappers in the markup tree. Check the
// source only for an otherwise matching control in the same container.
func outsideNestedTemplate(document *template.MarkupDocument, container, control *template.MarkupElement) bool {
	source := template.TextFrom(document, container.Line, container.Column)
	tail := template.TextFrom(document, control.Line, control.Column)
	if len(source) <= len(tail) {
		return false
	}
	before := source[:len(source)-len(tail)]
	return strings.Count(before, "<template") == strings.Count(before, "</template")
}

func exposesControls(wrapper *template.MarkupElement) bool {
	if !wrapper.IsIntrinsic || template.HasAttribute(wrapper, "onclick") {
		return false
	}
	switch wrapper.TagName {
	case "slot", "dialog", "template":
		return false
	case "details":
		_, open := template.StaticAttributeText(wrapper, "open")
		return open
	}
	return true
}

var hiddenClassToken = regexp.MustCompile(`(?:^|[^\w-])(?:hidden|invisible)(?:$|[^\w-])`)

func bindsHiddenClass(element *template.MarkupElement, document *template.MarkupDocument) bool {
	// Vue permits a static class and a separate conditional :class.
	for _, attribute := range element.Attributes {
		if attribute.Name == "class" && attribute.Value.Kind == template.MarkupValueDynamic && hiddenClassToken.MatchString(template.WrittenValue(document, attribute)) {
			return true
		}
	}
	return false
}

func hiddenByClass(element *template.MarkupElement) bool {
	classes := layerClasses(element)
	return classes["hidden"] || classes["invisible"]
}

func independentControl(control *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	if !canDelegateActivation(control, ancestors) {
		return false
	}
	if control.TagName == "a" {
		_, linked := template.StaticAttributeText(control, "href")
		return linked && template.AttributeNamed(control, "onclick").PreventsDefault
	}
	// A submit or reset button also acts on its form.
	return template.IsStaticValue(control, "type", "button") || (!template.HasAttribute(control, "form") &&
		!slices.ContainsFunc(ancestors, func(parent *template.MarkupElement) bool { return parent.TagName == "form" }))
}

func angularToggle(element *template.MarkupElement, document *template.MarkupDocument) string {
	click := template.AttributeNamed(element, "onclick")
	if click == nil || click.HandlerText != "" || !strings.HasPrefix(template.TextFrom(document, click.Line, click.Column), "(click)") || hasOtherEvent(element, click) {
		return ""
	}
	toggle := toggleAssignment.FindStringSubmatch(strings.TrimSpace(template.WrittenValue(document, click)))
	if toggle == nil || toggle[1] != toggle[2] || !strings.Contains(toggle[1], ".") || strings.HasPrefix(toggle[1], "$event.") {
		return ""
	}
	return toggle[1]
}

func repeatsAngularToggle(element *template.MarkupElement, context *RuleContext) bool {
	if len(context.Ancestors) == 0 || len(element.Children) != 0 {
		return false
	}
	action := angularToggle(element, context.Document)
	if action == "" {
		return false
	}
	parent := context.Ancestors[len(context.Ancestors)-1]
	if !parent.IsIntrinsic || parent.HasSpreadAttributes || len(parent.Children) < 2 || template.HasAttribute(parent, "onclick") {
		return false
	}
	document := context.Document
	if parent.IsConditional {
		document = angularRow(document, parent)
		if document == nil || len(document.Roots) != 1 {
			return false
		}
		parent = document.Roots[0]
	}
	return holdsToggleButton(parent, context.Ancestors, func(control *template.MarkupElement) bool {
		return !hasAnyAttribute(control, []string{"loading", "readonly", "href", "to"}) &&
			angularToggle(control, document) == action && outsideNestedTemplate(document, parent, control)
	})
}

func holdsToggleButton(parent *template.MarkupElement, ancestors []*template.MarkupElement, offersToggle func(*template.MarkupElement) bool) bool {
	for _, child := range parent.Children {
		if child.IsConditional || child.HasSpreadAttributes || template.IsPossiblyHidden(child) || hiddenByClass(child) || styleMayHide(child) || template.HasAttribute(child, "inert") {
			continue
		}
		if plainButtonName.MatchString(child.TagName) {
			if independentControl(child, ancestors) && offersToggle(child) {
				return true
			}
			continue
		}
		if exposesControls(child) &&
			holdsToggleButton(child, append(ancestors[:len(ancestors):len(ancestors)], child), offersToggle) {
			return true
		}
	}
	return false
}

type angularRowKey struct{ parent *template.MarkupElement }

var angularOpeningTag = regexp.MustCompile(`^<(?:[^"'<>]|"[^"]*"|'[^']*')+>`)

// The parser marks every control inside @for conditional. Parse only this
// row, once, so an inner @if still disqualifies the alternative button.
func angularRow(document *template.MarkupDocument, parent *template.MarkupElement) *template.MarkupDocument {
	return document.Memo(angularRowKey{parent}, func() any {
		last := parent
		for len(last.Children) > 0 {
			last = last.Children[len(last.Children)-1]
		}
		source := template.TextFrom(document, parent.Line, parent.Column)
		tail := template.TextFrom(document, last.Line, last.Column)
		end := angularOpeningTag.FindStringIndex(tail)
		if end == nil || len(tail) > len(source) {
			return (*template.MarkupDocument)(nil)
		}
		return template.TemplateDocument(document.File, source[:len(source)-len(tail)+end[1]], template.DialectAngular, nil)
	}).(*template.MarkupDocument)
}

var rowClick = regexp.MustCompile(`^([\w$]+(?:\.[\w$]+)*)\s*\?\s*\(\s*\)\s*=>\s*(?:void\s+)?([\w$]+)\(\s*\)\s*:\s*undefined$`)
var rowKeys = regexp.MustCompile(`^\{\s*if\s*\(\s*([\w$]+)\.target\s*===\s*([\w$]+)\.currentTarget\s*&&\s*\(\s*` +
	`([\w$]+)\.key\s*===\s*["']Enter["']\s*\|\|\s*([\w$]+)\.key\s*===\s*["'] ["']\s*\)\s*\)\s*\{\s*` +
	`([\w$]+)\.preventDefault\(\s*\)\s*;\s*(?:void\s+)?([\w$]+)\(\s*\)\s*;?\s*\}\s*\}$`)

func enabledValue(expression, guard string) string {
	condition, choices, found := strings.Cut(expression, "?")
	if !found || strings.TrimSpace(condition) != guard {
		return ""
	}
	enabled, disabled, found := strings.Cut(choices, ":")
	if !found || strings.TrimSpace(disabled) != "undefined" {
		return ""
	}
	return strings.TrimSpace(enabled)
}

func enabledAttribute(document *template.MarkupDocument, child *template.MarkupElement, name, guard string) string {
	attribute := template.AttributeNamed(child, name)
	if attribute == nil || attribute.Value.Kind != template.MarkupValueDynamic {
		return ""
	}
	return enabledValue(template.WrittenValue(document, attribute), guard)
}

func keysCallAction(handler, action string) bool {
	event, body := eventArrow(handler)
	match := rowKeys.FindStringSubmatch(body)
	if match == nil || action == event || match[len(match)-1] != action {
		return false
	}
	for _, receiver := range match[1 : len(match)-1] {
		if receiver != event {
			return false
		}
	}
	return true
}

// A conditional role and tab index only establish a keyboard path when
// exactly the same condition enables the click and both keyboard actions.
func repeatsChildKeys(wrapper *template.MarkupElement, context *RuleContext, click *template.MarkupAttribute) bool {
	if len(wrapper.Children) == 0 || !strings.Contains(click.HandlerText, "?") {
		return false
	}
	match := rowClick.FindStringSubmatch(click.HandlerText)
	if match == nil || hasOtherEvent(wrapper, click) {
		return false
	}
	guard, action := match[1], match[2]
	for _, child := range wrapper.Children {
		key := template.AttributeNamed(child, "onkeydown")
		if key == nil || (child.TagName != "div" && child.TagName != "span") || child.IsConditional || child.IsNativePropValue || child.HasSpreadAttributes ||
			!availableControl(child, context.Ancestors) || hiddenByClass(child) || bindsHiddenClass(child, context.Document) || hasOtherEvent(child, key) {
			continue
		}
		role := enabledAttribute(context.Document, child, "role", guard)
		if (role != `"button"` && role != "'button'") || enabledAttribute(context.Document, child, "tabindex", guard) != "0" {
			continue
		}
		if keysCallAction(enabledValue(key.HandlerText, guard), action) {
			return true
		}
	}
	return false
}

func eventArrow(handler string) (event, body string) {
	parameter, expression, ok := strings.Cut(handler, "=>")
	if !ok {
		return "", ""
	}
	parameter = strings.TrimSpace(parameter)
	if strings.HasPrefix(parameter, "(") && strings.HasSuffix(parameter, ")") {
		parameter = strings.TrimSpace(parameter[1 : len(parameter)-1])
	}
	if !identifier.MatchString(parameter) {
		return "", ""
	}
	return parameter, strings.TrimSpace(expression)
}

// Tab already performs this click's entire action on a focusable element.
func focusesSelf(click *template.MarkupAttribute) bool {
	event, body := eventArrow(click.HandlerText)
	return event != "" && body == event+".currentTarget.focus()"
}

var skipButtonClick = regexp.MustCompile(`^\{\s*if\s*\(\s*\(?([\w$]+)\.target(?:\s+as\s+\w+\))?\.closest\(\s*['"](?:a\s*,\s*)?button['"]\s*\)\s*\)\s*return\s*;\s*`)
var toggleCall = regexp.MustCompile(`^([\w$]+)\(\s*\(?([\w$]+)\)?\s*=>\s*!\s*([\w$]+)\s*\)$`)

func toggleSetter(action string) string {
	match := toggleCall.FindStringSubmatch(action)
	if match == nil || match[2] != match[3] {
		return ""
	}
	return match[1]
}

// Without the closest guard a button click can bubble and undo the toggle.
func repeatsButtonToggle(wrapper *template.MarkupElement, ancestors []*template.MarkupElement, click *template.MarkupAttribute) bool {
	if !strings.Contains(click.HandlerText, ".closest(") || hasOtherEvent(wrapper, click) {
		return false
	}
	event, body := eventArrow(click.HandlerText)
	guard := skipButtonClick.FindStringSubmatch(body)
	if guard == nil || guard[1] != event || !strings.HasSuffix(body, "}") {
		return false
	}
	action := strings.TrimSpace(strings.TrimSuffix(body[len(guard[0]):], "}"))
	setter := toggleSetter(strings.TrimSpace(strings.TrimSuffix(action, ";")))
	if setter == "" || setter == event {
		return false
	}
	return holdsToggleButton(wrapper, ancestors, func(button *template.MarkupElement) bool {
		activation := template.AttributeNamed(button, "onclick")
		if button.TagName != "button" || activation == nil || activation.CapturePhase || hasOtherEvent(button, activation) {
			return false
		}
		parameters, action, ok := strings.Cut(activation.HandlerText, "=>")
		return ok && strings.TrimSpace(parameters) == "()" && toggleSetter(strings.TrimSpace(action)) == setter
	})
}

var guardedBackdrop = regexp.MustCompile(`^\s*const\s+([\w$]+)\s*=\s*\(\s*([\w$]+)(?:\s*:\s*[\w$.]+)?\s*\)\s*=>\s*\{\s*` +
	`(?:([\w$]+)\.stopPropagation\(\)\s*;?\s*)?(?:([\w$]+)\.nativeEvent\.stopImmediatePropagation\(\)\s*;?\s*)?` +
	`if\s*\(\s*([\w$]+)\.target\s*===\s*([\w$]+)\.currentTarget\s*\)\s*\{\s*([\w$]+)\(\s*\)\s*;?\s*\}\s*(?:\}\s*;?)?\s*$`)
var buttonCall = regexp.MustCompile(`^\(\s*\)\s*=>\s*([\w$]+)\(\s*\)$`)

// A button click also bubbles to the layer. The target guard ensures the
// layer won't repeat or undo the button's action.
func repeatsGuardedBackdrop(layer *template.MarkupElement, context *RuleContext, ancestors []*template.MarkupElement, body string) bool {
	if len(layer.Children) == 0 || !strings.Contains(body, ".currentTarget") || layer.HasSpreadAttributes || !coversScreen(layer) {
		return false
	}
	click := template.AttributeNamed(layer, "onclick")
	match := guardedBackdrop.FindStringSubmatch(body)
	if match == nil || click == nil || click.HandlerText != match[1] || click.CapturePhase || hasOtherEvent(layer, click) {
		return false
	}
	event, action := match[2], match[7]
	for _, receiver := range match[3:7] {
		if receiver != "" && receiver != event {
			return false
		}
	}
	// declaredBody selects the first declaration. Require just that declaration
	// and this reference so another scope's handler cannot stand in for it.
	if event == action || strings.Count(context.Document.Text, click.HandlerText) != 2 {
		return false
	}
	named := isNamedButton(context)
	return holdsToggleButton(layer, ancestors, func(button *template.MarkupElement) bool {
		activation := template.AttributeNamed(button, "onclick")
		if button.TagName != "button" || activation == nil || activation.CapturePhase || hasOtherEvent(button, activation) {
			return false
		}
		call := buttonCall.FindStringSubmatch(activation.HandlerText)
		return call != nil && call[1] == action && !bindsHiddenClass(button, context.Document) && named(button)
	})
}

func repeatsClassClick(wrapper *template.MarkupElement, context *RuleContext, ancestors []*template.MarkupElement) bool {
	click := template.AttributeNamed(wrapper, "onclick")
	if click == nil || !strings.HasPrefix(click.HandlerText, "this.") || wrapper.HasSpreadAttributes || hasOtherEvent(wrapper, click) {
		return false
	}
	named := isNamedButton(context)
	return holdsToggleButton(wrapper, ancestors, func(button *template.MarkupElement) bool {
		activation := template.AttributeNamed(button, "onclick")
		return button.TagName == "button" && activation != nil && activation.ForwardsParentClick &&
			!activation.CapturePhase && !hasOtherEvent(button, activation) && !bindsHiddenClass(button, context.Document) && named(button)
	})
}
