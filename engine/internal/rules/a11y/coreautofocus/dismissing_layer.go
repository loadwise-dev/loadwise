package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const dismissingLayerReason = "This is the backdrop of an overlay: clicking it only closes what is open, and the file shows another way to close it. Check that way works from the keyboard."
const forwardedBackdropReason = "This is an empty backdrop that hands the click to its owner, which decides how else the overlay closes. Check that the owner offers Escape or a close button."

// The names people give the layer behind or around something that is open.
var layerName = regexp.MustCompile(`(?i)backdrop|overlay|scrim|veil|curtain|dimmer|\bmask|mask\b|click-?(?:away|outside|catcher)|outside`)

// Tailwind filters and stacking utilities share those words without making the element a layer.
var layerUtility = regexp.MustCompile(`(?:[\w-]+:)*(?:backdrop-(?:blur|filter|brightness|saturate|contrast|opacity|grayscale)|z-(?:overlay|mask))[\w/[\].-]*`)
var smallControlName = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:close|closer|btn|button|icon|arrow|chevron|cross)(?:$|[^a-z])`)

var closingVerb = regexp.MustCompile(`(?i)close|dismiss|hide|cancel|collapse|(?:clear|reset|exit|leave|blur|unfocus|defocus|deselect)|backdrop|overlay|outside|mask`)
var otherAction = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:open|show|select|start|play|stop|save|submit|goto|navigate|push|copy|delete|remove)\w*\(`)

// A state that is switched off or emptied: `setOpen(false)`, `menu.value = null`, `update(”)`.
var switchedOff = regexp.MustCompile(`\bset[A-Z]\w*\(\s*(?:false|null|undefined|''|""|\[\]|-1)?\s*\)|[\w$\])]\s*=\s*(?:false|null|undefined|''|"")(?:\W|$)|emit\(\s*(?:['"][\w:.-]+['"]\s*,\s*)?(?:false|null)\s*\)|\bon(?:Open|Show|Visible|Visibility)Change\(\s*false\s*\)`)
var flipped = regexp.MustCompile(`(?i)toggle|=\s*!|\(\s*!|=>\s*!`)
var switchedOn = regexp.MustCompile(`\(\s*true\s*\)|=\s*true\b`)

// `if (!this.state.open) setState({ open: true })` asks for the state and opens.
var raisedFlag = regexp.MustCompile(`:\s*true\b`)

// The layer answers only clicks that land on itself, or stands around a panel that keeps its own clicks.
var ownAreaGuard = regexp.MustCompile(
	`([\w$]+)\.target\s*(?:as\s+\w+\)?\s*)?===?\s*([\w$]+)\.currentTarget\b|([\w$]+)\.currentTarget\s*===?\s*([\w$]+)\.target\b|` +
		`\.target\s*===?\s*(?:this\b|[\w$.]+(?:Ref|\.\$el|\.current|\.value|\.nativeElement)\b)|` +
		`\.target\s*!==?\s*[\w$.]*currentTarget\s*\)\s*(?:\{\s*)?return\b|is\w*(?:Background|Backdrop|Outside|Blank|Empty)\w*\(|` +
		// A click inside the referenced content is ignored; `!ref.current.contains` means the reverse.
		`(?:&&|\|\||\()\s*[A-Za-z_$][\w$]*\.current\??\.contains\(\s*[\w$.]*[tT]arget\w*\s*\)\s*\)\s*(?:\{\s*)?return\b|` +
		// Closing only when the click is outside the referenced panel.
		`(?:&&|\|\||\()\s*!\s*[A-Za-z_$][\w$]*\.current\??\.contains\(\s*[\w$.]*[tT]arget(?:\s+as\s+\w+)?\s*\)\s*\)\s*(?:\{\s*)?(?:set[A-Z]|on[A-Z]|close|hide|dismiss)\w*\(`)
var innerPartGuard = regexp.MustCompile(`\.target\)?\.(?:closest|contains|classList)`)

// One `^` for both spellings: with one in each, Go searches the whole rest of the page.
var selfModifier = regexp.MustCompile(`^(?:(?:@|v-on:)click[\w.]*\.self|on:click[|\w]*\|self)\b`)

// dismissesLayer says why the element is a backdrop whose click a keyboard user does not need, or "". A focusable
// backdrop would only add a Tab stop without a purpose, so the way to close the overlay belongs in the overlay.
func dismissesLayer(element *template.MarkupElement, context *RuleContext) string {
	document := context.Document
	click := template.AttributeNamed(element, "onclick")
	handler := handlerSource(document, click)
	empty := isEmptyLayer(element, document)
	guarded := !empty && (selfModifier.MatchString(template.TextFrom(document, click.Line, click.Column)) ||
		guardsOwnArea(handler) || guardsOwnArea(namedBody(context, handler)))
	// A handler that asks which inner part was clicked is a backdrop's only when the element also looks like one.
	asksForPart := innerPartGuard.MatchString(handler) || innerPartGuard.MatchString(namedBody(context, handler))
	if !empty && !guarded && !asksForPart && !holdsPanel(element, document) && !holdsPanelDeeper(element, context) {
		return ""
	}
	if !isLayer(element, context) && !(guarded && len(element.Children) > 0) {
		return ""
	}
	if !closesSomething(handler, context, empty) && !(guarded && onlyClosesByCall(handler, context)) {
		return ""
	}
	switch {
	case offersAnotherClose(element, handler, context):
		return dismissingLayerReason
	case empty && standsAlone(element, document) && isOwnersHandler(handler, document):
		return forwardedBackdropReason
	}
	return ""
}

func guardsOwnArea(body string) bool {
	guard := ownAreaGuard.FindStringSubmatch(body)
	return guard != nil && guard[1] == guard[2] && guard[3] == guard[4]
}

var closingCall = regexp.MustCompile(`(?:^|[^\w$.])(?:on|handle)?(?:[Cc]lose|[Dd]ismiss)[A-Z\w]*\(\s*\)`)

// onlyClosesByCall is true for a named handler that, past its own-area guard, calls a closing function.
func onlyClosesByCall(handler string, context *RuleContext) bool {
	body := namedBody(context, handler)
	return closingCall.MatchString(body) && !otherAction.MatchString(functionHeader.ReplaceAllString(body, "")) && !switchedOn.MatchString(body)
}

// isEmptyLayer accepts an element without any text, or with nothing but empty decoration inside.
func isEmptyLayer(element *template.MarkupElement, document *template.MarkupDocument) bool {
	if element.TagName != "div" && element.TagName != "span" && element.TagName != "section" {
		return false
	}
	if len(element.Children) == 0 {
		return writtenEmpty(element, document) || element.StaticText != nil && strings.TrimSpace(*element.StaticText) == "" && element.HasOnlyElementChildren
	}
	return element.HasOnlyElementChildren && !slices.ContainsFunc(element.Children, func(child *template.MarkupElement) bool {
		return child.TagName != "div" || template.HasAttribute(child, "onclick") || !writtenEmpty(child, document)
	})
}

// holdsPanel accepts a layer around a panel that is a dialog or stops the clicks made inside it.
func holdsPanel(element *template.MarkupElement, document *template.MarkupDocument) bool {
	return slices.ContainsFunc(throughProviders(element.Children), func(child *template.MarkupElement) bool { return isPanel(child, document) })
}

func isPanel(part *template.MarkupElement, document *template.MarkupDocument) bool {
	if template.ExplicitRole(part) == "dialog" || template.HasAttribute(part, "aria-modal") || part.TagName == "dialog" {
		return true
	}
	click := template.AttributeNamed(part, "onclick")
	return click != nil && !isButton(part) && (click.NonActivating || strings.Contains(handlerSource(document, click), "stopPropagation") ||
		strings.Contains(firstWord(template.TextFrom(document, click.Line, click.Column)), "stop"))
}

// throughProviders looks past context providers, which add no element to the page.
func throughProviders(children []*template.MarkupElement) []*template.MarkupElement {
	var drawn []*template.MarkupElement
	for _, child := range children {
		if strings.HasSuffix(child.TagName, ".Provider") {
			drawn = append(drawn, throughProviders(child.Children)...)
		} else {
			drawn = append(drawn, child)
		}
	}
	return drawn
}

// firstWord is an attribute as written up to its value, with the event modifiers of a template.
func firstWord(source string) string {
	end := strings.IndexAny(source, "= \t\r\n>")
	if end < 0 {
		return source
	}
	return source[:end]
}

func isLayer(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	names, style := "", ""
	for _, attribute := range element.Attributes {
		value := attribute.Value.Text
		if attribute.Value.Kind == template.MarkupValueDynamic {
			value = template.WrittenValue(document, attribute)
		}
		switch attribute.Name {
		case "class", "classname", "id", "data-testid", "data-test", "ref":
			names += " " + value
		case "style":
			style = value
		}
	}
	names = layerUtility.ReplaceAllString(names, " ")
	if smallControlName.MatchString(names) {
		return false
	}
	return layerName.MatchString(names) || coversScreen(element) || fillsContainer(element) || coversByUtilities(names) ||
		fixedStyle.MatchString(style) && edgeStyle.MatchString(style) || namesLayerStyle(style, context) || styledAsLayer(element, context)
}

var positionedUtility = regexp.MustCompile(`(?:^|[^\w-])(?:fixed|absolute)(?:$|[^\w-])`)
var stretchedUtility = regexp.MustCompile(`(?:^|[^\w-])(?:inset-0|(?:w-full|w-screen)[^}]*[^\w-](?:h-full|h-screen)|(?:h-full|h-screen)[^}]*[^\w-](?:w-full|w-screen))(?:$|[^\w-])`)

// coversByUtilities reads the same utilities from a computed class list, such as `cn('fixed inset-0', open && 'x')`.
func coversByUtilities(names string) bool {
	return positionedUtility.MatchString(names) && stretchedUtility.MatchString(names)
}

var fixedStyle = regexp.MustCompile(`position['"]?\s*:\s*['"]?(?:fixed|absolute)`)
var edgeStyle = regexp.MustCompile(`(?:^|[^\w-])(?:inset|top)['"]?\s*:\s*['"]?0`)

type layerStylesKey struct{}

var moduleImport = regexp.MustCompile(`(?m)^\s*import\s+(?:\*\s+as\s+)?[\w$]+\s+from\s+['"](\.{1,2}/[^'"]*\.module\.(?:s?css|less))['"]`)

// layerStyles is the component's own styling: its style blocks, its CSS modules or the stylesheet beside an Angular
// template. It is read once per document, and only for an element that already looks like an empty layer.
func layerStyles(context *RuleContext) string {
	document := context.Document
	return document.Memo(layerStylesKey{}, func() any {
		if index := strings.Index(document.Text, "<style"); index >= 0 {
			return document.Text[index:]
		}
		if context.FileSystem == nil {
			return ""
		}
		var files []string
		if base, found := strings.CutSuffix(tspath.NormalizePath(document.File), ".html"); found && tspath.IsRootedDiskPath(base) {
			files = []string{base + ".scss", base + ".css"}
		} else if document.SourcePath != "" {
			for _, match := range moduleImport.FindAllStringSubmatch(document.Text, -1) {
				files = append(files, tspath.NormalizePath(tspath.CombinePaths(tspath.GetDirectoryPath(document.SourcePath), match[1])))
			}
		}
		styles := ""
		for _, file := range files {
			if text, ok := context.FileSystem.ReadFile(file); ok {
				styles += text
			}
		}
		return styles
	}).(string)
}

var classWord = regexp.MustCompile(`[A-Za-z_][\w-]*`)

func styledAsLayer(element *template.MarkupElement, context *RuleContext) bool {
	class := template.AttributeNamed(element, "class")
	if class == nil {
		return false
	}
	styles := layerStyles(context)
	if !strings.Contains(styles, "position") {
		return false
	}
	names := class.Value.Text
	if class.Value.Kind == template.MarkupValueDynamic {
		names = template.WrittenValue(context.Document, class)
	}
	return slices.ContainsFunc(classWord.FindAllString(names, -1), func(name string) bool {
		return context.Document.Memo(layerClassKey{name}, func() any { return isLayerClass(styles, name) }).(bool)
	})
}

type layerClassKey struct{ name string }

func isLayerClass(styles, name string) bool {
	if !strings.Contains(styles, "."+name) {
		return false
	}
	rule := template.DynamicPattern(`\.` + regexp.QuoteMeta(name) + `\s*(?:,[^{}]*)?\{([^{}]*)`).FindStringSubmatch(styles)
	return rule != nil && fixedStyle.MatchString(rule[1]) && edgeStyle.MatchString(rule[1])
}

// namedBody is the body of the function a handler names or only calls, "" for an inline handler.
func namedBody(context *RuleContext, handler string) string {
	if match := namedHandler.FindStringSubmatch(strings.TrimSpace(handler)); match != nil {
		return handlerBody(context, match[1])
	}
	call := singleCall.FindStringSubmatch(strings.TrimSpace(handler))
	if call == nil {
		return ""
	}
	return handlerBody(context, call[1])
}

var singleCall = regexp.MustCompile(`^(?:\(?[\w$\s,:.<>]*\)?\s*=>\s*)?(?:void\s+)?(?:this\.)?([A-Za-z_$][\w$]*)\([^()]*\)\s*;?$`)

var comment = regexp.MustCompile(`(?m)(?:^|\s)//[^\n]*$|/\*[^*]*\*/`)

// Sound or video that a closing function stops belongs to what it closes.
var stoppingCall = regexp.MustCompile(`\bstop(?:All)?(?:Sound|Audio|Video|Music|Playback)s?\(`)

type closingHandlerKey struct {
	handler string
	empty   bool
}

// closesSomething reports that the handler closes, hides or clears and does nothing that reads as another action. An
// empty layer over the screen exists only while something is open, so a toggle closes it too.
func closesSomething(handler string, context *RuleContext, empty bool) bool {
	return context.Document.Memo(closingHandlerKey{handler, empty}, func() any {
		return closesByAction(handler, namedBody(context, handler), empty)
	}).(bool)
}

func closesByAction(handler, body string, empty bool) bool {
	body = stoppingCall.ReplaceAllString(body, "")
	handler = strings.ReplaceAll(comment.ReplaceAllString(handler, ""), "closest", "")
	if switchedOn.MatchString(handler) || otherAction.MatchString(handler) || otherAction.MatchString(functionHeader.ReplaceAllString(body, "")) {
		return false
	}
	if closingVerb.MatchString(handler) || switchedOff.MatchString(handler) {
		return true
	}
	return switchedOff.MatchString(body) && !switchedOn.MatchString(body) ||
		empty && (flipped.MatchString(handler) || flipped.MatchString(body) && !raisedFlag.MatchString(body))
}

var ownersHandler = regexp.MustCompile(`^(?:\(\s*\)\s*=>\s*)?(?:this\.)?(?:props\??\.)?on[A-Za-z]\w*(?:\??\.)?(?:\(\s*\))?;?$`)
var ownersCloser = regexp.MustCompile(`^(?:(?:this\.)?props\.)?(?:hide|close|dismiss|cancel)(?:[A-Z]\w*)?$`)
var ownersEvent = regexp.MustCompile(`^(?:\$?emit|dispatch|this\.\$emit)\(|^(?:this\.)?[\w$]+\.emit\(`)

// isReceived reports that the name is one of the props the file takes out of its parameter or out of `props`.
func isReceived(name string, document *template.MarkupDocument) bool {
	if strings.Contains(name, "props.") {
		return true
	}
	return template.DynamicPattern(`\{[^{}();]*\b` + regexp.QuoteMeta(name) + `\b[^{}();]*\}\s*(?::[^=;]*)?(?:\)\s*(?:=>|\{)|=\s*(?:this\.)?props\b)`).MatchString(document.Text)
}

// isOwnersHandler accepts a callback or event of the component, which the file itself does not define.
func isOwnersHandler(handler string, document *template.MarkupDocument) bool {
	handler = strings.TrimSpace(handler)
	return ownersEvent.MatchString(handler) || ownersCloser.MatchString(handler) && isReceived(handler, document) ||
		ownersHandler.MatchString(handler) && declaredBody(document, strings.TrimSuffix(handler, "()")) == ""
}

var closerPassedOn = regexp.MustCompile(`(?i)^on(?:close|dismiss|cancel|hide|openchange|requestclose|clickoutside|escape|update:(?:model-?value|open|show|visible))$|^set\w*(?:open|visible|show)|^close`)
var overlayComponent = regexp.MustCompile(`(?:Dialog|Modal|Drawer|Sheet|Popover)(?:\.?(?:Root|Content|Panel))?$`)

// offersAnotherClose looks for a second way to close: an Escape handler, a control that closes the same thing, a field
// or button that switches it, or a component that is handed the closing function.
func offersAnotherClose(layer *template.MarkupElement, handler string, context *RuleContext) bool {
	document := context.Document
	closes := closingOf(handler, context)
	if escapeCloses(context, closes) {
		return true
	}
	rendersApart := func(step *template.MarkupElement) bool {
		return excludesBranch(layer, step, document) || insideInertTemplate(layer, step, document)
	}
	controls := closingControlsOf(context)
	compared := controls.compared(closes, document)
	return slices.ContainsFunc(controls.candidates(closes), func(action *closingAction) bool {
		return action.closes(compared) && slices.ContainsFunc(action.controls, func(candidate *closingControl) bool {
			return candidate.control != layer && candidate.isShownBeside(layer) &&
				!rendersApart(candidate.control) && !slices.ContainsFunc(candidate.path, rendersApart)
		})
	})
}

var escapeWords = regexp.MustCompile(`['"]Esc(?:ape)?['"]|\.esc(?:ape)?\b|\buseEscape\w*|\bonEscape\w*`)
var listensForKeys = regexp.MustCompile(`(?i)key(?:down|up|press)|hotkey|useKey|useEscape|onEscape`)

// How far after the key's name the closing call may stand in a key handler.
const escapeReach = 300

type escapeHandlersKey struct{}

// escapeHandlers is the code after each mention of the Escape key in the file and its component script, found once
// per document because every layer asks for it.
func escapeHandlers(context *RuleContext) []string {
	return context.Document.Memo(escapeHandlersKey{}, func() any {
		return append(codeAfterEscape(context.Document.Text), codeAfterEscape(ComponentScript(context))...)
	}).([]string)
}

func codeAfterEscape(source string) []string {
	if !listensForKeys.MatchString(source) {
		return nil
	}
	var handlers []string
	for _, key := range escapeMentions(source) {
		after, _, _ := strings.Cut(source[key[0]:min(key[0]+escapeReach, len(source))], "break")
		if next := anotherKeyNumber.FindStringIndex(after); next != nil {
			after = after[:next[0]]
		}
		handlers = append(handlers, untilHandlerEnds(after))
	}
	return handlers
}

var escapeHook = regexp.MustCompile(`^useEscape\w*(?:<[^<>()]*>)?\(`)

// untilHandlerEnds leaves out what follows the function, or the hook call, that names the key: the next function, or
// the click itself, may close the layer while Escape does something else.
func untilHandlerEnds(code string) string {
	if hook := escapeHook.FindString(code); hook != "" {
		return hook + enclosedArguments(code[len(hook):])
	}
	depth := 0
	for index := range len(code) {
		switch code[index] {
		case '{':
			depth++
		case '}':
			depth--
		}
		if depth < 0 {
			return code[:index]
		}
	}
	return code
}

// escapeCloses reports that a key handler names Escape and then runs what the layer's click runs.
func escapeCloses(context *RuleContext, layer closing) bool {
	return slices.ContainsFunc(escapeHandlers(context), func(after string) bool {
		return layer.state != nil && layer.state.MatchString(after) ||
			slices.ContainsFunc(layer.calls, func(name string) bool {
				return mentionsName(after, name) || mentionsName(after, "this."+name) || strings.Contains(after, name+"Ref.current(") && holdsLatest(context, name)
			})
	})
}

// holdsLatest is true when `<name>Ref` is kept pointing at the function, as React code does for listeners.
func holdsLatest(context *RuleContext, name string) bool {
	quoted := regexp.QuoteMeta(name)
	return template.DynamicPattern(`\b` + quoted + `Ref\s*=\s*useRef\(\s*` + quoted + `\s*\)|\b` + quoted + `Ref\.current\s*=\s*` + quoted + `\b`).
		MatchString(context.Document.Text)
}

// closing is what a layer's click does: the functions it runs and the state it switches off.
type closing struct {
	handler string
	calls   []string
	state   *regexp.Regexp
	// states are the names of the states it switches off.
	states []string
	// clears finds code that can switch off the state the handler itself switches off, nil when it names none.
	clears       *regexp.Regexp
	handlerCalls string
}

func closingOf(handler string, context *RuleContext) closing {
	handler = strings.TrimSpace(handler)
	body := namedBody(context, handler)
	layer := closing{handler: handler, handlerCalls: handlerCalls(handler)}
	if name := namedHandler.FindStringSubmatch(handler); name != nil {
		layer.calls = append(layer.calls, name[1])
	}
	for _, call := range functionCall.FindAllStringSubmatch(functionHeader.ReplaceAllString(handler+"\n"+body, ""), -1) {
		if closingVerb.MatchString(call[1]) && !slices.Contains(layer.calls, call[1]) {
			layer.calls = append(layer.calls, call[1])
		}
	}
	if match := clearedName.FindStringSubmatch(handler + "\n" + body); match != nil {
		layer.states = append(layer.states, match[1]+match[2]+match[3])
		state := regexp.QuoteMeta(match[1] + match[2] + match[3])
		layer.state = regexp.MustCompile(`(?:\bset|\btoggle)` + state + `(?:$|\(\s*(?:[^\st)]|t[^r]|\)))|(?:^|[^\w$])` + state + `(?:\.value)?\s*=\s*(?:[^=\st]|t[^r])`)
	}
	if cleared := clearedState.FindStringSubmatch(handler); cleared != nil {
		layer.states = append(layer.states, cleared[1]+cleared[2])
		// The control must be able to clear the state, so one that only sets it to true opens the layer instead.
		change := `(?:^|[^\w$])` + regexp.QuoteMeta(cleared[2]) + `(?:\.value)?\s*=\s*(?:[^=\st]|t[^r])`
		if cleared[1] != "" {
			change = `\bset` + regexp.QuoteMeta(cleared[1]) + `\(\s*(?:[^\st]|t[^r])`
		}
		layer.clears = regexp.MustCompile(change)
	}
	return layer
}

// excludesBranch: `v-if="wide"` and `v-if="!wide"` never render together.
func excludesBranch(layer, control *template.MarkupElement, document *template.MarkupDocument) bool {
	if !layer.IsConditional || !control.IsConditional || !hasFileSuffix(document.File, ".vue") {
		return false
	}
	shown := vueIfFlag.FindStringSubmatch(template.TextFrom(document, layer.Line, layer.Column))
	other := vueIfFlag.FindStringSubmatch(template.TextFrom(document, control.Line, control.Column))
	return shown != nil && other != nil && (shown[1] == "!"+other[1] || other[1] == "!"+shown[1])
}

// insideInertTemplate: Vue leaves a `<template>` without a directive out of the page, and the markup tree drops it.
func insideInertTemplate(layer, control *template.MarkupElement, document *template.MarkupDocument) bool {
	if !hasFileSuffix(document.File, ".vue") {
		return false
	}
	from, to := template.TextFrom(document, layer.Line, layer.Column), template.TextFrom(document, control.Line, control.Column)
	return len(from) > len(to) && strings.Contains(from[:len(from)-len(to)], "<template>")
}

// isReachableCloser accepts a native control that Tab reaches and that a plain click activates.
func isReachableCloser(control *template.MarkupElement, ancestors []*template.MarkupElement, document *template.MarkupDocument) bool {
	click := template.AttributeNamed(control, "onclick")
	if !control.IsIntrinsic || click == nil || guardedVueClick.MatchString(template.TextFrom(document, click.Line, click.Column)) {
		return false
	}
	switch control.TagName {
	case "button", "a":
		return independentControl(withoutComputedTabindex(withoutComputedDisabled(control)), ancestors)
	case "input", "select", "textarea":
		return canDelegateActivation(control, ancestors)
	}
	return false
}

// standsAlone reports that the file is only the backdrop: it shows no control and no other click, so what the overlay
// holds, and how it closes, is written elsewhere.
func standsAlone(layer *template.MarkupElement, document *template.MarkupDocument) bool {
	usable := document.Memo(usableElementsKey{}, func() any {
		return slices.DeleteFunc(template.WalkElements(document.Roots), func(element *template.MarkupElement) bool {
			return !element.IsIntrinsic || !TabbableControls[element.TagName] && element.TagName != "a" && !template.HasAttribute(element, "onclick")
		})
	}).([]*template.MarkupElement)
	return !slices.ContainsFunc(usable, func(other *template.MarkupElement) bool { return other != layer })
}

type usableElementsKey struct{}

var clearedName = regexp.MustCompile(`\bset([A-Z$][\w$]*)\(|([A-Za-z_$][\w$]*)(?:\.value)?\s*=\s*(?:false|null|undefined|!|''|"")|toggle([A-Z]\w*)\(`)
