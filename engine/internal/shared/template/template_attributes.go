// Turns the attribute spellings of HTML, Vue, Svelte and Angular templates into the one name and value shape the rules
// read.
package template

import (
	"html"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

// TemplateDialect is the markup dialect a region is read as.
type TemplateDialect string

const (
	DialectHTML    TemplateDialect = "html"
	DialectVue     TemplateDialect = "vue"
	DialectSvelte  TemplateDialect = "svelte"
	DialectAngular TemplateDialect = "angular"
)

type normalizedKind string

const (
	normalizedAttributeKind       normalizedKind = "attribute"
	normalizedSvelteUndefinedKind normalizedKind = "svelte-undefined-click"
	normalizedSpreadKind          normalizedKind = "spread"
	normalizedConditionalKind     normalizedKind = "conditional"
	normalizedIgnoredKind         normalizedKind = "ignored"
)

// normalizedAttribute is NormalizedAttribute, what one written attribute means to the rules. kind attribute carries
// name, value and the flags; kind conditional carries visibilityDirective ("v-show" or "") and externalThen. The kind
// svelte-undefined-click is an apparent global undefined that must be checked for shadowing after reading the
// component; spread means the attribute may supply attributes the source does not show (`v-bind="obj"`,
// `{...props}`); ignored is a directive such as `v-if` or `*ngIf` that is not an HTML attribute at all.
type normalizedAttribute struct {
	kind                normalizedKind
	name                string
	value               MarkupAttributeValue
	nonActivating       bool
	capturePhase        bool
	preventsDefault     bool
	twoWayBinding       bool
	visibilityDirective string
	externalThen        bool
}

var spread = normalizedAttribute{kind: normalizedSpreadKind}
var ignored = normalizedAttribute{kind: normalizedIgnoredKind}
var conditional = normalizedAttribute{kind: normalizedConditionalKind}

var eventIgnoredPrefixes = []string{"class:", "style:", "transition:", "in:", "out:", "animate:", "let:"}

// angularContentProperties fill the element at runtime. They stay in the model as dynamic attributes so a rule reading
// an element's literal text can tell the runtime content replaces it.
var angularContentProperties = jskit.NewSet("innerhtml", "textcontent", "innertext")
var angularFormFieldPath = jsre.MustCompile(`^(?:[a-z_$][\w$]*\.)*([a-z_$][\w$]*)$`, "i")
var vueContentDirectives = jskit.NewSet("v-html", "v-text")
var alpineNonContentDirective = jsre.MustCompile(`^x-(?:data|transition|ref|id|cloak|ignore)(?:[.:]|$)`, "")

// vueBuiltInDirectives neither fill the element nor add attributes to it.
var vueBuiltInDirectives = jskit.NewSet("v-for", "v-once", "v-pre", "v-cloak", "v-memo", "v-slot", "v-is")

func hasInterpolation(dialect TemplateDialect, value string) bool {
	if dialect == DialectHTML {
		return ServerTemplateMarker.Test(value)
	}
	if dialect == DialectSvelte {
		return strings.Contains(value, "{")
	}
	return strings.Contains(value, "{{")
}

// `@click.stop`, `(click)="$event.stopPropagation()"` or `on:click={(e) => e.stopPropagation()}` keeps a click inside
// a panel from reaching a backdrop. It does not activate the element but still allows a button to submit its form.
// Each whitespace run has one place to match, so a long run of spaces cannot make the test backtrack. The arrow
// parameter starts with a name or a parenthesis, never a space, for the same reason.
var propagationOnlyHandler = jsre.MustCompile(`^\s*(?:(?:\([\w$]*\)|[\w$]+)\s*=>\s*)?(?:\{\s*)?(?:[\w$]+\.(?:stopPropagation|stopImmediatePropagation|preventDefault)\(\)\s*(?:;\s*)?)+(?:\}\s*)?$`, "")

// `@click="() => {}"` does nothing, so it is no more a way to activate the element than a propagation-only handler. A
// Svelte `on:click={…}` value keeps its closing brace, hence the optional second one.
var emptyHandler = jsre.MustCompile(`^\s*(?:(?:\([\w$]*\)|[\w$]+)\s*=>\s*)?\{\s*\}\s*$`, "")

// A preceding call can throw before the event is cancelled.
var cancelsFirst = jsre.MustCompile(`^[;\s]*\$event\.preventDefault\(\)\s*(?:;|$)`, "")
var vueFocusHandler = jsre.MustCompile(`^([a-zA-Z_$][\w$]*)\??\.focus\(\);?$`, "")
var angularThen = jsre.MustCompile(`(?:[;,]|\s)then(?:\s|:)`, "")
var tabindexNumber = jsre.MustCompile(`^[+-]?(?:0|[1-9]\d*)$`, "")
var nativePreventDefault = jsre.MustCompile(`^\s*event\.preventDefault\(\)\s*(?:;|$)`, "")

func nonActivatingClick() normalizedAttribute {
	return normalizedAttribute{
		kind:          normalizedAttributeKind,
		name:          "onclick",
		value:         MarkupAttributeValue{Kind: MarkupValueDynamic},
		nonActivating: true,
	}
}

func eventAttribute(event string, rawValue string, isBareAllowed bool, hasPreventModifier bool, alwaysListens bool) normalizedAttribute {
	isBare := jskit.Trim(rawValue) == ""
	name := "on" + event
	propagationOnly := rawValue != "" && propagationOnlyHandler.Test(rawValue)
	nonActivating := (isBare && isBareAllowed) || propagationOnly || (rawValue != "" && emptyHandler.Test(rawValue))
	preventsDefault := hasPreventModifier || (alwaysListens && rawValue != "" && cancelsFirst.Test(rawValue))
	if nonActivating && !preventsDefault {
		if event == "click" && propagationOnly {
			return nonActivatingClick()
		}
		return ignored
	}
	return normalizedAttribute{
		kind:            normalizedAttributeKind,
		name:            name,
		value:           MarkupAttributeValue{Kind: MarkupValueDynamic},
		nonActivating:   nonActivating,
		preventsDefault: preventsDefault,
	}
}

func dynamicAttribute(name string) normalizedAttribute {
	return normalizedAttribute{kind: normalizedAttributeKind, name: name, value: MarkupAttributeValue{Kind: MarkupValueDynamic}}
}

// Bindings normally need an expression evaluator. A literal integer tabindex is unambiguous in all three dialects.
func boundAttribute(name, expression string) normalizedAttribute {
	if name == "tabindex" {
		value := jskit.Trim(expression)
		if tabindexNumber.Test(value) {
			return normalizedAttribute{kind: normalizedAttributeKind, name: name, value: MarkupAttributeValue{Kind: MarkupValueStatic, Text: value}}
		}
	}
	return dynamicAttribute(name)
}

func twoWayBoundValue() normalizedAttribute {
	return normalizedAttribute{
		kind:          normalizedAttributeKind,
		name:          "value",
		value:         MarkupAttributeValue{Kind: MarkupValueDynamic},
		twoWayBinding: true,
	}
}

func withoutModifiers(argument string) string {
	return strings.SplitN(argument, ".", 2)[0]
}

// Preserve nonblank source text so consumers that resolve references do not decode it twice.
func normalizeBlankName(dialect TemplateDialect, text string) string {
	if dialect == DialectHTML && strings.Contains(text, "&") && jskit.Trim(html.UnescapeString(text)) == "" {
		return ""
	}
	return text
}

func plainAttribute(dialect TemplateDialect, name string, rawValue string, isBraced bool) normalizedAttribute {
	if isBraced || (rawValue != "" && hasInterpolation(dialect, rawValue)) {
		return dynamicAttribute(name)
	}
	source := rawValue
	// Decode literal values before comparing roles, heading levels, focus and input-type tokens.
	needsDecoding := name == "role" || name == "tabindex" || (dialect == DialectHTML && name == "type") ||
		(name == "aria-level" && (dialect == DialectHTML || dialect == DialectVue))
	text := source
	if needsDecoding && strings.Contains(source, "&") {
		text = DecodeCharacterReferences(source, nil)
	} else if name == "aria-label" || name == "title" {
		text = normalizeBlankName(dialect, source)
	}
	return normalizedAttribute{kind: normalizedAttributeKind, name: name, value: MarkupAttributeValue{Kind: MarkupValueStatic, Text: text}}
}

// keptDirective is the few directives the rules read: what fills the element at runtime, and whether it renders at
// all. The second result is false where the TS returns undefined.
func keptDirective(name string, rawValue string) (normalizedAttribute, bool) {
	if withoutModifiers(name) == "v-show" {
		if jskit.Trim(rawValue) == "true" {
			return ignored, true
		}
		return normalizedAttribute{kind: normalizedConditionalKind, visibilityDirective: "v-show"}, true
	}
	if vueContentDirectives.Has(name) {
		return dynamicAttribute(name), true
	}
	if conditionalDirectiveNames.Has(name) {
		return conditional, true
	}
	// A custom directive (`v-t`, `v-safe-html`) can set the element's text or attributes, so it stays in the model.
	directive := withoutModifiers(name)
	if strings.HasPrefix(name, "v-") && !vueBuiltInDirectives.Has(strings.Split(directive, ":")[0]) {
		return dynamicAttribute(directive), true
	}
	return normalizedAttribute{}, false
}

// Vue applies modifiers in the order written, and a guard (`.self`, `.ctrl`, `.exact`, `.left`, a key name) returns
// before the rest run, so `@click.ctrl.prevent` lets a plain click through. These modifiers never skip the handler.
var vueNonGuardModifiers = jskit.NewSet("stop", "capture", "native")

const vuePreventModifier = "prevent"

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

// vuePreventsFirst is true when `.prevent` runs on every event: no guard modifier is written before it.
func vuePreventsFirst(modifiers []string) bool {
	if containsString(modifiers, "once") || containsString(modifiers, "passive") {
		return false
	}
	preventIndex := -1
	for index, modifier := range modifiers {
		if modifier == vuePreventModifier {
			preventIndex = index
			break
		}
	}
	if preventIndex == -1 {
		return false
	}
	for _, modifier := range modifiers[:preventIndex] {
		if !vueNonGuardModifiers.Has(modifier) {
			return false
		}
	}
	return true
}

func vueCapturePhase(event string, modifiers []string, normalized normalizedAttribute) normalizedAttribute {
	if event == "click" && containsString(modifiers, "capture") && normalized.kind == normalizedAttributeKind && normalized.name == "onclick" {
		normalized.capturePhase = true
	}
	return normalized
}

func vueEventAttribute(eventName string, rawValue string) normalizedAttribute {
	parts := strings.Split(eventName, ".")
	event, modifiers := parts[0], parts[1:]
	if event == "click" && len(modifiers) == 0 && rawValue != "" {
		if match := vueFocusHandler.Exec(jskit.Trim(rawValue)); match != nil {
			if focusTarget, _ := match.Group(1); focusTarget != "" {
				return normalizedAttribute{
					kind:  normalizedAttributeKind,
					name:  "onclick",
					value: MarkupAttributeValue{Kind: MarkupValueDynamic, FocusTarget: focusTarget},
				}
			}
		}
	}
	preventsDefault := vuePreventsFirst(modifiers)
	if event == "click" && jskit.Trim(rawValue) == "" && containsString(modifiers, "stop") && !preventsDefault {
		return vueCapturePhase(event, modifiers, nonActivatingClick())
	}
	if strings.HasPrefix(event, "[") {
		return ignored
	}
	everyNonGuard := true
	for _, modifier := range modifiers {
		if !vueNonGuardModifiers.Has(modifier) {
			everyNonGuard = false
			break
		}
	}
	return vueCapturePhase(event, modifiers, eventAttribute(event, rawValue, true, preventsDefault, everyNonGuard))
}

func vueAttribute(name string, rawValue string, plain func() normalizedAttribute) normalizedAttribute {
	if name == "v-bind" || name == "v-on" {
		return normalizedAttribute{kind: normalizedSpreadKind, name: name}
	}
	boundName := ""
	isBound := false
	if strings.HasPrefix(name, ":") {
		boundName, isBound = name[1:], true
	} else if strings.HasPrefix(name, "v-bind:") {
		boundName, isBound = name[7:], true
	}
	if isBound {
		argument := withoutModifiers(boundName)
		if strings.HasPrefix(argument, "[") {
			return spread
		}
		return boundAttribute(argument, rawValue)
	}
	eventName := ""
	isEvent := false
	if strings.HasPrefix(name, "@") {
		eventName, isEvent = name[1:], true
	} else if strings.HasPrefix(name, "v-on:") {
		eventName, isEvent = name[5:], true
	}
	if isEvent {
		return vueEventAttribute(eventName, rawValue)
	}
	if name == "v-model" || strings.HasPrefix(name, "v-model.") {
		return twoWayBoundValue()
	}
	if strings.HasPrefix(name, "v-model:") {
		return dynamicAttribute(withoutModifiers(name[8:]))
	}
	if strings.HasPrefix(name, "v-") || strings.HasPrefix(name, "#") {
		if kept, ok := keptDirective(name, rawValue); ok {
			return kept
		}
		return ignored
	}
	return plain()
}

// propertyToAttributeName: `[ariaLabel]` and `[htmlFor]` are DOM property names; rules compare attribute names. An
// `aria…` input that is no ARIA property (RouterLink's `[ariaCurrentWhenActive]`) keeps its property name, so it never
// reaches the aria- check.
func propertyToAttributeName(property string) string {
	if property == "htmlfor" {
		return "for"
	}
	if property == "classname" {
		return "class"
	}
	if !strings.HasPrefix(property, "aria") || strings.Contains(property, "-") {
		return property
	}
	attributeName := "aria-" + property[4:]
	if ValidAttributeNames.Has(attributeName) {
		return attributeName
	}
	return property
}

func angularProperty(inner string, rawValue string) normalizedAttribute {
	if inner == "formfield" || inner == "formcontrol" {
		if boundField := angularBoundField(rawValue); boundField != "" {
			return normalizedAttribute{
				kind:  normalizedAttributeKind,
				name:  inner,
				value: MarkupAttributeValue{Kind: MarkupValueDynamic, BoundField: boundField},
			}
		}
	}
	if strings.HasPrefix(inner, "attr.") {
		return boundAttribute(inner[5:], rawValue)
	}
	if inner == "style.display" || inner == "style.visibility" {
		return dynamicAttribute("style")
	}
	if strings.HasPrefix(inner, "class.") || strings.HasPrefix(inner, "style.") || strings.HasPrefix(inner, "@") {
		return ignored
	}
	if angularContentProperties.Has(inner) {
		return dynamicAttribute(inner)
	}
	return boundAttribute(propertyToAttributeName(inner), rawValue)
}

// angularBoundField is the field a form field expression names, "" where it names none.
func angularBoundField(rawValue string) string {
	if rawValue == "" {
		return ""
	}
	match := angularFormFieldPath.Exec(jskit.Trim(rawValue))
	if match == nil {
		return ""
	}
	boundField, _ := match.Group(1)
	return boundField
}

func angularAttribute(name string, rawValue string, plain func() normalizedAttribute) normalizedAttribute {
	if name == "*ngif" && rawValue != "" && angularThen.Test(rawValue) {
		return normalizedAttribute{kind: normalizedConditionalKind, externalThen: true}
	}
	if strings.HasPrefix(name, "[(") {
		if !strings.HasSuffix(name, ")]") || name == "[(ngmodel)]" {
			return ignored
		}
		property := name[2 : len(name)-2]
		if property == "value" {
			return twoWayBoundValue()
		}
		return dynamicAttribute(propertyToAttributeName(property))
	}
	if strings.HasPrefix(name, "[") && strings.HasSuffix(name, "]") {
		// sliceText: the name `[` (or `(`) both starts and ends the pattern, where the JS slice(1, -1) gives "".
		return angularProperty(sliceText(name, 1, len(name)-1), rawValue)
	}
	if strings.HasPrefix(name, "(") && strings.HasSuffix(name, ")") {
		event := withoutModifiers(sliceText(name, 1, len(name)-1))
		if strings.HasPrefix(event, "@") {
			return ignored
		}
		return eventAttribute(event, rawValue, true, false, true)
	}
	if conditionalDirectiveNames.Has(name) {
		return conditional
	}
	if strings.HasPrefix(name, "*") || strings.HasPrefix(name, "#") || strings.HasPrefix(name, "@") {
		return ignored
	}
	return plain()
}

var firstArrowCancellation = jsre.MustCompile(`^(?:\(\s*([\w$]+)\s*\)|([\w$]+))\s*=>\s*\{\s*([\w$]+)\.preventDefault\(\)\s*(?:;|})`, "")
var svelteArrowParameter = jsre.MustCompile(`^(?:\(([\w$]+)\)|([\w$]+))\s*=>`, "")
var receiverPreventDefault = jsre.MustCompile(`(?<![\w$])([\w$]+)\.preventDefault\(\)`, "g")

func svelteClick(rawValue string) normalizedAttribute {
	value := jskit.Trim(rawValue)
	if value == "" || value == "null" {
		return ignored
	}
	if value == "undefined" {
		return normalizedAttribute{kind: normalizedSvelteUndefinedKind}
	}
	if !propagationOnlyHandler.Test(value) && !emptyHandler.Test(value) {
		if cancellation := firstArrowCancellation.Exec(value); cancellation != nil {
			parameter, matched := cancellation.Group(1)
			if !matched {
				parameter, _ = cancellation.Group(2)
			}
			receiver, _ := cancellation.Group(3)
			if parameter == receiver {
				return normalizedAttribute{
					kind:            normalizedAttributeKind,
					name:            "onclick",
					value:           MarkupAttributeValue{Kind: MarkupValueDynamic},
					preventsDefault: true,
				}
			}
		}
		return dynamicAttribute("onclick")
	}
	event := ""
	hasEvent := false
	if parameter := svelteArrowParameter.Exec(value); parameter != nil {
		if first, matched := parameter.Group(1); matched {
			event, hasEvent = first, true
		} else if second, matched := parameter.Group(2); matched {
			event, hasEvent = second, true
		}
	}
	for _, match := range receiverPreventDefault.All(value) {
		receiver, _ := match.Group(1)
		if hasEvent && receiver == event {
			return ignored
		}
	}
	return nonActivatingClick()
}

// svelteConditionalCancellation: Svelte wraps preventDefault in self and trusted guards regardless of the written
// modifier order. A child click or a synthetic click can therefore bypass cancellation.
var svelteConditionalCancellation = jskit.NewSet("once", "passive", "self", "trusted")

func svelteAttribute(name string, rawValue string, isBraced bool, plain func() normalizedAttribute) normalizedAttribute {
	// A bare `on:click` forwards the event to the component's parent, which makes the element clickable all the same.
	if strings.HasPrefix(name, "on:") {
		parts := strings.Split(name[3:], "|")
		event, modifiers := parts[0], parts[1:]
		alwaysListens := true
		for _, modifier := range modifiers {
			if svelteConditionalCancellation.Has(modifier) {
				alwaysListens = false
				break
			}
		}
		cancels := alwaysListens && containsString(modifiers, "preventdefault")
		// `on:click|stopPropagation` with no handler keeps a click inside, as Vue's `@click.stop` does.
		if event == "click" && jskit.Trim(rawValue) == "" && containsString(modifiers, "stoppropagation") && !cancels {
			return nonActivatingClick()
		}
		normalized := eventAttribute(event, rawValue, false, cancels, alwaysListens)
		if event == "click" && containsString(modifiers, "capture") && normalized.kind == normalizedAttributeKind {
			normalized.capturePhase = true
		}
		return normalized
	}
	if name == "onclick" && isBraced {
		return svelteClick(rawValue)
	}
	if KeyboardHandlerNames.Has(name) && isBraced && rawValue != "" &&
		(emptyHandler.Test(rawValue) || propagationOnlyHandler.Test(rawValue)) {
		return ignored
	}
	if name == "tabindex" && isBraced {
		return boundAttribute(name, rawValue)
	}
	if strings.HasPrefix(name, "bind:") {
		bound := name[5:]
		if bound == "value" {
			return twoWayBoundValue()
		}
		if bound == "this" {
			return ignored
		}
		return dynamicAttribute(bound)
	}
	// An action (`use:tooltip`) runs on the element and can set its text or attributes.
	if strings.HasPrefix(name, "use:") {
		return dynamicAttribute(name)
	}
	for _, prefix := range eventIgnoredPrefixes {
		if strings.HasPrefix(name, prefix) {
			return ignored
		}
	}
	return plain()
}

// htmlAttribute: a plain .html file can still hold Angular, Vue or Alpine bindings (`[alt]`, `:alt`, `x-bind:alt`);
// reading them with the framework rules avoids reporting an attribute that is only spelled differently.
func htmlAttribute(name string, rawValue string, plain func() normalizedAttribute) normalizedAttribute {
	if bound, ok := polymerBoundAttribute(name, rawValue); ok {
		return dynamicAttribute(bound)
	}
	if runsForClicksElsewhere(name) {
		return ignored
	}
	if strings.HasPrefix(name, "[") || strings.HasPrefix(name, "(") || strings.HasPrefix(name, "*") {
		return angularAttribute(name, rawValue, plain)
	}
	if strings.HasPrefix(name, ":") || strings.HasPrefix(name, "@") || strings.HasPrefix(name, "v-") {
		return vueAttribute(name, rawValue, plain)
	}
	// Alpine state and transition directives cannot supply a name like an unknown Vue directive can.
	if alpineNonContentDirective.Test(name) {
		return dynamicAttribute(name)
	}
	if strings.HasPrefix(name, "x-") {
		return vueAttribute("v-"+name[2:], rawValue, plain)
	}
	if name == "onclick" {
		return nativeClickAttribute(rawValue, plain())
	}
	return plain()
}

// nativeClickAttribute: a native handler stays in the model, because other rules read any inline handler as page
// scripting, but a blank or empty one, or one that only stops propagation, does not make the element activatable, as in
// the framework dialects.
func nativeClickAttribute(rawValue string, kept normalizedAttribute) normalizedAttribute {
	if kept.kind == normalizedAttributeKind && rawValue != "" && nativePreventDefault.Test(rawValue) {
		kept.preventsDefault = true
		if propagationOnlyHandler.Test(rawValue) {
			kept.nonActivating = true
		}
		return kept
	}
	handler := eventAttribute("click", rawValue, true, false, true)
	nonActivating := handler.kind == normalizedIgnoredKind || (handler.kind == normalizedAttributeKind && handler.nonActivating)
	if nonActivating && kept.kind == normalizedAttributeKind {
		kept.nonActivating = true
		return kept
	}
	return kept
}

// normalizeAttribute: `rawValue` is the text between the quotes ("" when the attribute has no value); `isBraced` marks
// a Svelte `name={expr}` value. The TypeScript tells a missing value from an empty one nowhere in this file, so both
// are the empty string here.
func normalizeAttribute(dialect TemplateDialect, rawName string, rawValue string, isBraced bool) normalizedAttribute {
	name := jskit.ToLowerCase(rawName)
	plain := func() normalizedAttribute {
		return plainAttribute(dialect, name, rawValue, isBraced)
	}
	if dialect == DialectVue {
		return vueAttribute(name, rawValue, plain)
	}
	if dialect == DialectAngular {
		return angularAttribute(name, rawValue, plain)
	}
	if dialect == DialectSvelte {
		return svelteAttribute(name, rawValue, isBraced, plain)
	}
	return htmlAttribute(name, rawValue, plain)
}
