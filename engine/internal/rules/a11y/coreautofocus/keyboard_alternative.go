package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

var buttonComponentName = regexp.MustCompile(`(?:Button|Btn|-button|-btn)(?:Base)?$`)

// A button component under its own name, such as `Button`, `VBtn` or `el-button`. A longer prefix (`CopyButton`,
// `CloseButton`) names an action the component performs itself, but one that names a look (`PlainButton`) does not.
var plainButtonName = regexp.MustCompile(`^(?:(?:Plain|Base|Basic|Raw|Styled|Icon|Text|Primary|Secondary|Ghost|Outline|Flat|Round)|[A-Z][a-z0-9]?|N8n|[a-z]{1,3}-)?(?:Button|Btn|button|btn)(?:Base)?$`)
var tooltipName = regexp.MustCompile(`(?:Tooltip|-tooltip)$`)
var linkComponentName = regexp.MustCompile(`^(?:Link|NuxtLink|RouterLink|nuxt-link|router-link)$`)

// A control with one of these acts on its own, so activating it need not do what the wrapper does.
var ownActionNames = append([]string{"onmousedown", "onpointerdown", "onkeydown", "onkeyup"}, activationHandlerNames...)

var rawHtmlAttributes = []string{"v-html", "innerhtml", "dangerouslysetinnerhtml"}

// isButtonOrLink accepts native buttons and links, and components whose name plainly says they render one.
func isButtonOrLink(element *template.MarkupElement) bool {
	if isButton(element) {
		return true
	}
	hasDestination := template.HasAttribute(element, "href") || template.HasAttribute(element, "to") || template.HasAttribute(element, "routerlink")
	if element.TagName == "a" || linkComponentName.MatchString(element.TagName) {
		return hasDestination && !template.HasAttribute(element, "custom")
	}
	return false
}

func hasAnyAttribute(element *template.MarkupElement, names []string) bool {
	return slices.ContainsFunc(names, func(name string) bool { return template.HasAttribute(element, name) })
}

func isButton(element *template.MarkupElement) bool {
	return element.TagName == "button" || (!element.IsIntrinsic && buttonComponentName.MatchString(element.TagName))
}

// isNamedButton accepts a button with something to name it that is not a link: activating a link leaves the page,
// and an icon-only button announces nothing that stands for the wrapper's action.
func isNamedButton(context *RuleContext) func(*template.MarkupElement) bool {
	return func(element *template.MarkupElement) bool {
		if !(element.TagName == "button" || plainButtonName.MatchString(element.TagName)) || template.HasAttribute(element, "href") || template.HasAttribute(element, "to") {
			return false
		}
		return hasAnyAttribute(element, []string{"aria-label", "aria-labelledby", "title", "label"}) || !writtenEmpty(element, context.Document)
	}
}

func holdsOwnedControl(parent *template.MarkupElement, ancestors []*template.MarkupElement, matches func(*template.MarkupElement) bool) bool {
	return holdsReachableControl(parent, ancestors, matches, func(control *template.MarkupElement) bool {
		return !hasAnyAttribute(control, ownActionNames)
	})
}

// A component in between may handle the keys itself and an element with a click handler
// may stop the click, so neither is looked through.
func holdsReachableControl(parent *template.MarkupElement, ancestors []*template.MarkupElement, matches, offersAction func(*template.MarkupElement) bool) bool {
	for _, child := range parent.Children {
		if child.IsConditional || template.IsPossiblyHidden(child) || styleMayHide(child) || template.HasAttribute(child, "inert") || hiddenAtEveryWidth(child) {
			continue
		}
		if matches(child) {
			// What a component that renders a button was found to spread into it cannot bring a handler.
			if (!child.HasSpreadAttributes || child.RendersNativeButton) && canDelegateActivation(child, ancestors) && offersAction(child) {
				return true
			}
			continue
		}
		// A slot's content is only the fallback for what the parent passes in. A tooltip only renders its trigger.
		if (child.IsIntrinsic || tooltipName.MatchString(child.TagName)) && child.TagName != "slot" &&
			!template.HasAttribute(child, "onclick") &&
			holdsReachableControl(child, append(ancestors[:len(ancestors):len(ancestors)], child), matches, offersAction) {
			return true
		}
	}
	return false
}

var queriesAnchor = regexp.MustCompile(`querySelector(?:<[^>]*>)?\(\s*['"]a(?:\[href\])?['"]\s*\)`)
var clicksIt = regexp.MustCompile(`\.click\(\s*\)`)

// forwardsToLink accepts a card whose handler, a function the file declares, only clicks the anchor the card holds.
func forwardsToLink(element *template.MarkupElement, ancestors []*template.MarkupElement, context *RuleContext) bool {
	handler := handlerSource(context.Document, template.AttributeNamed(element, "onclick"))
	body := declaredBody(context.Document, handler)
	isLink := func(child *template.MarkupElement) bool { return !isButton(child) && isButtonOrLink(child) }
	return queriesAnchor.MatchString(body) && clicksIt.MatchString(body) && holdsOwnedControl(element, ancestors, isLink)
}

// The handler asks whether the click landed on a link. A class or variable with "link" in its name can be on any tag.
var servesAnchors = regexp.MustCompile(`(?:closest|matches)(?:\?\.)?(?:<[^<>()]*>)?\(\s*['"](?:a(?:$|[^\w-])|:any-link)|` +
	`(?:tagName|nodeName)(?:\??\.to(?:Lower|Upper)Case\(\))?\s*[!=]==?\s*['"][aA]['"]|HTMLAnchorElement`)

// openLink and onAnchorClick follow a link. copyLink and openLinkMenu do something with any click.
var followsAnchors = regexp.MustCompile(`(?i)(?:^on|open|follow|visit|handle|click|intercept|delegate)\w*(?:link|anchor)s?$|(?:link|anchor)\w*click`)

const leavesHandler = `\s*\)\s*(?:\{\s*)?return\s*(?:[;}\n]|$)`

// A condition without a "not", so the handler returns when the click did land on a link.
var returnsOnAnchor = regexp.MustCompile(`if\s*\([^!;{}]*(?:` + servesAnchors.String() + `)[^!;{}]*` + leavesHandler)

// The same condition about a click that did not land on one: `tagName !== 'A'`, `closest('a') === null`.
var asksForNoAnchor = regexp.MustCompile(`(?:tagName|nodeName)[^!=]*!=|(?:closest|matches)(?:\?\.)?(?:<[^<>()]*>)?\([^()]*\)\s*===?\s*(?:null|undefined|false)\b`)
var foundAnchor = regexp.MustCompile(`(?:const|let)\s+([\w$]+)\s*=[^=;]*(?:` + servesAnchors.String() + `)`)
var returnsOnFound = regexp.MustCompile(`if\s*\(\s*([\w$]+)` + leavesHandler)

type declarationsKey struct{}

var declaration = regexp.MustCompile(`(?m)^([ \t]*)(?:export\s+)?(?:async\s+)?(?:function|const|let)\s+([\w$]+)`)

// declarations maps each name the file declares to its first declaration's match, found once.
func declarations(document *template.MarkupDocument) map[string][]int {
	return document.Memo(declarationsKey{}, func() any {
		found := map[string][]int{}
		for _, match := range declaration.FindAllStringSubmatchIndex(document.Text, -1) {
			name := document.Text[match[4]:match[5]]
			if _, known := found[name]; !known {
				found[name] = match
			}
		}
		return found
	}).(map[string][]int)
}

// declaredBody is the text of the function or value the file declares under the name, up to the first closing brace
// indented like the declaration; "" for any other handler.
func declaredBody(document *template.MarkupDocument, name string) string {
	match, found := declarations(document)[name]
	if !found {
		return ""
	}
	return bodyAt(document.Text, match)
}

// bodyAt is the text of the declaration that the match of its head points to.
func bodyAt(text string, header []int) string {
	indent := text[header[2]:header[3]]
	if firstLine, _, _ := strings.Cut(text[header[0]:], "\n"); isWholeDeclaration(firstLine) {
		return firstLine
	}
	body, _, _ := strings.Cut(text[header[0]:], "\n"+indent+"}")
	return body
}

// isWholeDeclaration reports a line that leaves no bracket or expression open, so the declaration ends with it.
func isWholeDeclaration(line string) bool {
	line = strings.TrimRight(line, " \t\r")
	open := 0
	for _, bracket := range []string{"(", "{", "["} {
		open += strings.Count(line, bracket)
	}
	for _, bracket := range []string{")", "}", "]"} {
		open -= strings.Count(line, bracket)
	}
	return open == 0 && !strings.HasSuffix(line, "=") && !strings.HasSuffix(line, "=>")
}

// delegatesInnerLinks accepts the handler of a block of injected HTML that serves clicks on the anchors in it.
// Injected HTML alone is not enough: the same element may copy, zoom or start editing on any click.
func delegatesInnerLinks(element *template.MarkupElement, context *RuleContext) bool {
	if !hasAnyAttribute(element, rawHtmlAttributes) {
		return false
	}
	handler, name := handlerSource(context.Document, template.AttributeNamed(element, "onclick")), clickHandlerName(element, context.Document)
	// The name of a function written elsewhere is all there is to go by.
	if name != "" && handlerBody(context, name) == "" {
		return followsAnchors.MatchString(name)
	}
	body := handler + declaredBody(context.Document, name)
	return servesAnchors.MatchString(body) && !leavesAnchors(body)
}

// leavesAnchors: the handler returns for a click on a link, so what it does is for all other clicks.
func leavesAnchors(body string) bool {
	if slices.ContainsFunc(returnsOnAnchor.FindAllString(body, -1), func(condition string) bool { return !asksForNoAnchor.MatchString(condition) }) {
		return true
	}
	lookup, found := foundAnchor.FindStringSubmatch(body), returnsOnFound.FindStringSubmatch(body)
	return lookup != nil && found != nil && lookup[1] == found[1]
}

var classPrefix = regexp.MustCompile(`^(?:uno-|tw-)`)

func layerClasses(element *template.MarkupElement) map[string]bool {
	classes, found := template.StaticAttributeText(element, "class")
	if !found {
		return nil
	}
	has := map[string]bool{}
	for _, class := range strings.Fields(classes) {
		has[classPrefix.ReplaceAllString(class, "")] = true
	}
	return has
}

// coversScreen reads the class list of a fixed layer over the whole viewport.
func coversScreen(element *template.MarkupElement) bool {
	has := layerClasses(element)
	stretched := has["inset-0"] || has["top-0"] && has["right-0"] && has["bottom-0"] && has["left-0"] || (has["top-0"] && has["left-0"] && (has["w-full"] || has["w-screen"]) && (has["h-full"] || has["h-screen"]))
	return has["fixed"] && stretched
}

var escapeKeyHandling = regexp.MustCompile(`['"]Esc(?:ape)?['"]|\.esc(?:ape)?\b|\buseEscape|\bonEscape`)
var closingWord = regexp.MustCompile(`(?i)close|dismiss`)
var clearedState = regexp.MustCompile(`\bset([A-Z$][\w$]*)\(\s*false\s*\)|([A-Za-z_$][\w$]*)(?:\.value)?\s*=\s*false\b`)
var identifier = regexp.MustCompile(`^[A-Za-z_$][\w$]*$`)

// A tag that closes itself, or is closed with only blank space inside.
var emptyTag = regexp.MustCompile(`^<[\w.-]+(?:[^<>"'{}/]|/[^>]|"[^"]*"|'[^']*'|\{(?:[^{}]|\{(?:[^{}]|\{[^{}]*\})*\})*\}|=>)*?(?:/>|>\s*</)`)

// IsWrittenEmpty reports that nothing, not even text, stands between the tags.
func IsWrittenEmpty(element *template.MarkupElement, document *template.MarkupDocument) bool {
	return writtenEmpty(element, document)
}

func writtenEmpty(element *template.MarkupElement, document *template.MarkupDocument) bool {
	return len(element.Children) == 0 && emptyTag.MatchString(template.TextFrom(document, element.Line, element.Column))
}

type escapeHandlingKey struct{}

func handlesEscape(document *template.MarkupDocument) bool {
	return document.Memo(escapeHandlingKey{}, func() any { return escapeKeyHandling.MatchString(document.Text) }).(bool)
}

// isClosableBackdrop accepts an empty screen-wide layer that closes something on click when the file shows another
// way to close it: an Escape handler, or a control a keyboard user can reach.
func isClosableBackdrop(element *template.MarkupElement, context *RuleContext) bool {
	if !coversScreen(element) {
		return false
	}
	if !writtenEmpty(element, context.Document) {
		return false
	}
	if handlesEscape(context.Document) {
		return true
	}
	handler := handlerSource(context.Document, template.AttributeNamed(element, "onclick"))
	closes := closingOf(handler, context)
	controls := closingControlsOf(context)
	compared := controls.compared(closes, context.Document)
	return slices.ContainsFunc(controls.candidates(closes), func(action *closingAction) bool {
		return action.closesSame(compared) && slices.ContainsFunc(action.controls, func(candidate *closingControl) bool {
			return candidate.control != element && isButtonOrLink(candidate.control) && !template.IsPossiblyHidden(candidate.control)
		})
	})
}

// handlerSource is the handler's expression. The parser keeps it for JSX only, so a template's is read where the
// attribute is written.
func handlerSource(document *template.MarkupDocument, attribute *template.MarkupAttribute) string {
	if attribute == nil {
		return ""
	}
	if attribute.HandlerText != "" {
		return attribute.HandlerText
	}
	return template.WrittenValue(document, attribute)
}

func closesByName(control *template.MarkupElement, document *template.MarkupDocument) bool {
	return slices.ContainsFunc([]string{"aria-label", "title"}, func(name string) bool {
		label := template.AttributeNamed(control, name)
		return label != nil && closingWord.MatchString(label.Value.Text+handlerSource(document, label))
	})
}

var functionCall = regexp.MustCompile(`([A-Za-z_$][\w$]*)\s*(?:\?\.)?\(`)
var focusCall = regexp.MustCompile(`^(?:focus|blur|(?:on|handle)?Focus\w*|(?:on|handle)[A-Z]\w*Focus\w*)$`)
var assignment = regexp.MustCompile(`(?:^|[^=!<>])=(?:[^=>]|$)`)
var functionHeader = regexp.MustCompile(`\bfunction\s+[\w$]+`)
var localDeclaration = regexp.MustCompile(`\b(?:const|let)\s+[\w$]+\s*=`)

// Calls that only find where the click landed or keep it from travelling.
var neutralCalls = map[string]bool{
	"if": true, "closest": true, "contains": true, "includes": true, "matches": true, "querySelector": true,
	"stopPropagation": true, "preventDefault": true, "useCallback": true,
}

var textFieldName = regexp.MustCompile(`^(?:input|textarea|select)$|(?:Input|TextArea|Textarea|-input|-textarea)$`)

// holdsTextField reports whether the wrapper holds a field a keyboard user can Tab to.
func holdsTextField(parent *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	return slices.ContainsFunc(parent.Children, func(child *template.MarkupElement) bool {
		inside := append(ancestors[:len(ancestors):len(ancestors)], child)
		if !textFieldName.MatchString(child.TagName) {
			return !template.HasAttribute(child, "inert") && !template.IsPossiblyHidden(child) && holdsTextField(child, inside)
		}
		// A computed `disabled` may be false.
		if _, written := template.StaticAttributeText(child, "disabled"); written {
			return false
		}
		enabled := *child
		enabled.Attributes = slices.DeleteFunc(slices.Clone(child.Attributes), func(attribute *template.MarkupAttribute) bool {
			return attribute.Name == "disabled"
		})
		return canDelegateActivation(&enabled, ancestors)
	})
}

// onlyMovesFocus reports whether all the handler does is move focus, or drop it, and which of the two.
func onlyMovesFocus(body string) (only bool, gives bool) {
	// The name of a function declaration is not a call.
	body = functionHeader.ReplaceAllString(body, "")
	if assignment.MatchString(localDeclaration.ReplaceAllString(body, "")) {
		return false, false
	}
	for _, call := range functionCall.FindAllStringSubmatch(body, -1) {
		switch {
		case focusCall.MatchString(call[1]):
			only = true
			gives = gives || call[1] != "blur"
		case !neutralCalls[call[1]]:
			return false, false
		}
	}
	return only, gives
}

var onlyStopsPropagation = regexp.MustCompile(`^[^{]*\{\s*(?:[\w$]+\.(?:stopPropagation|preventDefault)\(\)\s*;?\s*)+(?:\}\s*;?)?$`)

// A handler that reacts only to a click on the element itself, not on anything it holds.
var actsOnBlankAreaOnly = regexp.MustCompile(`^(?:\([^()]*\)|[\w$]+)\s*=>\s*(?:\{\s*)?(?:` +
	`if\s*\(\s*[\w$]+\.target\s*===\s*[\w$]+\.currentTarget\s*\)\s*(?:\{[^{}]*\}|[^;{}]+;?)|` +
	`[\w$]+\.target\s*===\s*[\w$]+\.currentTarget\s*&&\s*[^;{}]+;?)\s*(?:\}\s*)?$`)

var anchorLookup = regexp.MustCompile(`(?:const|let)\s+([\w$]+)\s*=[^;]*closest(?:<[^>]*>)?\(\s*['"]a(?:\[href\])?['"]\s*\)`)

// servesOnlyAnchors: the handler looks up the anchor that was clicked and returns when there is none, so it only
// serves links, which a keyboard already activates.
func servesOnlyAnchors(body string) bool {
	lookup := anchorLookup.FindStringSubmatch(body)
	return lookup != nil &&
		regexp.MustCompile(`if\s*\(\s*!`+regexp.QuoteMeta(lookup[1])+`\b[^\n]*\s*(?:\{\s*)?return\b`).MatchString(body)
}

var navigationStart = regexp.MustCompile(`\b(?:push|replace|navigate|goto|open)\(\s*`)
var navigationEnd = regexp.MustCompile(`^\s*[,)]`)

// The handler's only statement sends the page to an address.
var assignedLocation = regexp.MustCompile(`^\s*(?:window\.|document\.)?location(?:\.href)?\s*=\s*['"]([^'"]*)['"]\s*;?\s*$`)

func assignsAddress(body, address string) bool {
	assigned := assignedLocation.FindStringSubmatch(body)
	return assigned != nil && assigned[1] == address
}

// offeredLink is a link, and whether a condition on it or around it can leave it out.
type offeredLink struct {
	*template.MarkupElement
	guarded bool
}

// shownLinks are the links that a keyboard user can reach when they render: not hidden or out of Tab order.
func shownLinks(elements []*template.MarkupElement, guarded bool) []offeredLink {
	var shown []offeredLink
	for _, element := range elements {
		if template.IsPossiblyHidden(element) || template.HasAttribute(element, "inert") || hiddenByStyle(element) || hiddenAtEveryWidth(element) {
			continue
		}
		inBranch := guarded || element.IsConditional
		if isButtonOrLink(element) && !isButton(element) && !template.IsStaticValue(element, "tabindex", "-1") {
			shown = append(shown, offeredLink{element, inBranch})
		}
		shown = append(shown, shownLinks(element.Children, inBranch)...)
	}
	return shown
}

// The words between the two branches of a choice, in JSX, Vue and the template languages.
var betweenBranches = regexp.MustCompile(`>\s*\)?\s*:\s*\(?\s*<|\sv-else(?:[\s>]|$)|(?:\{%-?|\{:|@)\s*else\b`)

// Another choice starts or the first one ends, so what follows is not its other branch.
var anotherChoice = regexp.MustCompile(`\sv-(?:else-)?if\s*=|\bendif\b|\{/if|(?:\{%-?|\{#|@)\s*if\b|\belse\s+if\b|\bels?e?if\b|\?\s*\(?\s*<`)

var elseBlock = regexp.MustCompile(`\}\s*@else\s*\{`)

// hiddenByStyle reads only a written-out style: a computed one mostly sets colors.
func hiddenByStyle(element *template.MarkupElement) bool {
	style, written := template.StaticAttributeText(element, "style")
	return written && inlineDisplayNone.Test(style)
}

// alwaysOffered: a guarded link needs a second one to the same address in the other branch of the choice.
func alwaysOffered(link offeredLink, target string, links []offeredLink, document *template.MarkupDocument) bool {
	return !link.guarded || slices.ContainsFunc(links, func(other offeredLink) bool {
		return other != link && other.guarded && linkTarget(other.MarkupElement, document) == target &&
			standInBranches(link.MarkupElement, other.MarkupElement, document)
	})
}

func standInBranches(link, other *template.MarkupElement, document *template.MarkupDocument) bool {
	first := template.TextFrom(document, link.Line, link.Column)
	second := template.TextFrom(document, other.Line, other.Column)
	if len(first) < len(second) {
		first, second, link, other = second, first, other, link
	}
	// The condition of the first link starts the choice, so its own tag is left out.
	between := strings.TrimPrefix(first[:len(first)-len(second)], ownTag(link, document))
	return betweenBranches.MatchString(">"+between+ownTag(other, document)) && !anotherChoice.MatchString(between) && !leavesExpression(between)
}

// leavesExpression: a closing brace too many ends the JSX expression the first link stands in.
func leavesExpression(between string) bool {
	depth := 0
	for _, letter := range elseBlock.ReplaceAllString(between, "") {
		switch letter {
		case '{':
			depth++
		case '}':
			depth--
		}
		if depth < 0 {
			return true
		}
	}
	return false
}

func linkTarget(link *template.MarkupElement, document *template.MarkupDocument) string {
	destination := template.AttributeNamed(link, "href")
	if destination == nil {
		destination = template.AttributeNamed(link, "to")
	}
	if destination == nil {
		return ""
	}
	return strings.TrimSpace(template.WrittenValue(document, destination))
}

// repeatsOwnLink: the handler navigates to the very destination a link inside the wrapper has.
func repeatsOwnLink(element *template.MarkupElement, body string, document *template.MarkupDocument) bool {
	starts := navigationStart.FindAllStringIndex(body, -1)
	if len(starts) == 0 && !assignedLocation.MatchString(body) {
		return false
	}
	links := shownLinks(element.Children, false)
	for _, link := range links {
		target := linkTarget(link.MarkupElement, document)
		if target == "" || target == "#" || !alwaysOffered(link, target, links, document) ||
			shadowsTarget(body, target) || !linkGoesAsClicked(link.MarkupElement, body, target, document) {
			continue
		}
		for _, start := range starts {
			if tail, ok := strings.CutPrefix(body[start[1]:], target); ok && navigationEnd.MatchString(tail) {
				return true
			}
		}
		if assignsAddress(body, target) {
			return true
		}
	}
	return false
}

// repeatsChangeHandler: the same handler also listens for changes, so it watches the controls inside as their events
// bubble rather than offering an action of its own.
func repeatsChangeHandler(element *template.MarkupElement, document *template.MarkupDocument) bool {
	click := handlerSource(document, template.AttributeNamed(element, "onclick"))
	if click == "" {
		return false
	}
	return handlerSource(document, template.AttributeNamed(element, "onchange")) == click ||
		handlerSource(document, template.AttributeNamed(element, "oninput")) == click
}

// hasDelegatedKeys: the element is a Tab stop and a container above it listens for keys.
func hasDelegatedKeys(element *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	focus := template.AttributeNamed(element, "tabindex")
	return focus != nil && focus.Value.Kind == template.MarkupValueStatic && hasNonnegativeTabindex(focus.Value.Text) &&
		slices.ContainsFunc(ancestors, func(ancestor *template.MarkupElement) bool {
			return handlerMayActivate(template.AttributeNamed(ancestor, "onkeydown"))
		})
}

type handlerFactsKey struct{ handler string }

// handlerFacts are what a handler's body alone shows.
type handlerFacts struct {
	body                                  string
	onlyStops, onlyBlankArea, onlyAnchors bool
	onlyFocus, givesFocus                 bool
}

// factsOf reads a handler once per document, however many elements share it.
func factsOf(document *template.MarkupDocument, handler string) handlerFacts {
	return document.Memo(handlerFactsKey{handler}, func() any {
		body := declaredBody(document, handler)
		if body == "" {
			body = handler
		}
		facts := handlerFacts{
			body:          body,
			onlyStops:     onlyStopsPropagation.MatchString(body),
			onlyBlankArea: actsOnBlankAreaOnly.MatchString(body),
			onlyAnchors:   servesOnlyAnchors(body),
		}
		facts.onlyFocus, facts.givesFocus = onlyMovesFocus(body)
		return facts
	}).(handlerFacts)
}

// clickOnlyHandling says why the handler itself shows no action a keyboard user is missing, "" when it may have one.
func clickOnlyHandling(element *template.MarkupElement, context *RuleContext) string {
	facts := factsOf(context.Document, handlerSource(context.Document, template.AttributeNamed(element, "onclick")))
	ancestors := append(context.Ancestors[:len(context.Ancestors):len(context.Ancestors)], element)
	switch {
	case facts.onlyStops:
		return "The handler only keeps the click from travelling further."
	// A click that only moves focus offers nothing when Tab reaches the field it focuses, or when it only drops focus.
	case facts.onlyFocus && (!facts.givesFocus || holdsTextField(element, ancestors)):
		return "The handler only moves focus, which the Tab key already does."
	case facts.onlyBlankArea:
		return "The handler reacts only to clicks on the element's own empty area."
	case facts.onlyAnchors:
		return "The handler serves the clicks of the links inside the element."
	case repeatsOwnLink(element, facts.body, context.Document):
		return "The handler goes where a link inside the element already leads."
	case repeatsChangeHandler(element, context.Document):
		return "The same handler listens for changes, so it watches the controls inside."
	case repeatsGuardedBackdrop(element, context, ancestors, facts.body):
		return "The backdrop responds only to a direct click and an accessible button inside it calls the same action."
	case repeatsClassClick(element, context, ancestors):
		return "A nested keyboard-accessible button stops propagation and calls the same action as the wrapper."
	}
	return ""
}

var vueClick = regexp.MustCompile(`^(?:@|v-on:)click\s*=`)
var vueStoppedClick = regexp.MustCompile(`^(?:@|v-on:)click\.stop(?:\s|=|/?>)`)
var vueModelUpdate = regexp.MustCompile(`^(?:@|v-on:)update:model-value\s*=`)
var vueEventReference = regexp.MustCompile(`\$event\b`)
var vueChecked = regexp.MustCompile(`^(?::|v-bind:)checked\s*=`)
var toggleAssignment = regexp.MustCompile(`^([\w$.]+)\s*=\s*!\s*([\w$.]+)\s*;?$`)

func vueControl(element *template.MarkupElement) bool {
	return isButton(element) || strings.HasSuffix(element.TagName, "Checkbox") || strings.HasSuffix(element.TagName, "Switch")
}

// Vue's normalized attributes omit modifiers and treat v-model:checked like :checked.
// Read the directives as written to avoid assuming a guarded click or a second update will work.
func sharesVueAction(element *template.MarkupElement, ancestors []*template.MarkupElement, document *template.MarkupDocument) bool {
	if !hasFileSuffix(document.File, ".vue") {
		return false
	}
	click := template.AttributeNamed(element, "onclick")
	if click == nil || hasOtherEvent(element, click) || !vueClick.MatchString(template.TextFrom(document, click.Line, click.Column)) {
		return false
	}
	handler := strings.TrimSpace(template.WrittenValue(document, click))
	// Identical expressions can act on different elements through $event.currentTarget.
	if handler == "" || vueEventReference.MatchString(handler) {
		return false
	}
	return holdsReachableControl(element, ancestors, vueControl, func(control *template.MarkupElement) bool {
		if hasAnyAttribute(control, []string{"loading", "readonly", "href", "to"}) {
			return false
		}
		childClick := template.AttributeNamed(control, "onclick")
		if childClick != nil {
			return repeatsVueAction(control, childClick, handler, document)
		}
		return !isButton(control) && reflectsVueToggle(control, handler, document)
	})
}

func repeatsVueAction(control *template.MarkupElement, click *template.MarkupAttribute, handler string, document *template.MarkupDocument) bool {
	// The child stops propagation so the wrapper cannot undo the same action.
	if !vueStoppedClick.MatchString(template.TextFrom(document, click.Line, click.Column)) {
		return false
	}
	action := click
	if click.NonActivating && strings.HasSuffix(control.TagName, "Checkbox") {
		action = template.AttributeNamed(control, "onupdate:model-value")
		if action == nil || !vueModelUpdate.MatchString(template.TextFrom(document, action.Line, action.Column)) {
			return false
		}
	}
	return !hasOtherEvent(control, click, action) && strings.TrimSpace(template.WrittenValue(document, action)) == handler
}

func hasOtherEvent(control *template.MarkupElement, allowed ...*template.MarkupAttribute) bool {
	for _, attribute := range control.Attributes {
		if strings.HasPrefix(attribute.Name, "on") && !slices.Contains(allowed, attribute) {
			return true
		}
	}
	return false
}

func reflectsVueToggle(control *template.MarkupElement, handler string, document *template.MarkupDocument) bool {
	if hasOtherEvent(control) {
		return false
	}
	checked := template.AttributeNamed(control, "checked")
	if checked == nil || !vueChecked.MatchString(template.TextFrom(document, checked.Line, checked.Column)) {
		return false
	}
	toggle := toggleAssignment.FindStringSubmatch(handler)
	return toggle != nil && toggle[1] == toggle[2] && toggle[1] == strings.TrimSpace(template.WrittenValue(document, checked))
}

// otherKeyboardPath says why the keyboard may already reach what clicking the element does, "" when the source shows
// no such way.
func otherKeyboardPath(element *template.MarkupElement, context *RuleContext) string {
	ancestors := append(context.Ancestors[:len(context.Ancestors):len(context.Ancestors)], element)
	switch {
	case holdsOwnedControl(element, ancestors, isNamedButton(context)) && !skipsButtonClicks(element, context):
		return "The wrapper holds a button without a handler of its own, whose keyboard activation reaches the wrapper."
	case holdsGuardedButton(element, context):
		return "The handler acts only while the button inside the wrapper is enabled, and keyboard activation of that button reaches the wrapper."
	case sharesVueAction(element, ancestors, context.Document):
		return "A control inside the wrapper repeats its action or reflects the same toggle."
	case repeatsInnerButtonBranches(element, context):
		return "Each branch of the handler runs what a button inside the element runs on its own click, under the same render condition."
	case forwardsToLink(element, ancestors, context):
		return "The handler only clicks the link inside the wrapper, which keyboard users can reach."
	case delegatesInnerLinks(element, context) || actsOnlyOnAnchors(element, context):
		return "The handler serves the clicks of the links inside the injected HTML."
	case isClosableBackdrop(element, context):
		return "The element is an empty screen-wide backdrop and the file shows another close control or an Escape handler."
	case repeatsBackdropDismissal(element, context):
		return "A keyboard-accessible control next to the empty backdrop emits the same dismissal event."
	case escapeRepeatsBackdrop(element, context):
		return "The registered Escape key handler calls the same action as this empty backdrop."
	case repeatsAngularToggle(element, context):
		return "A nearby button in the same template row toggles the same property."
	case hasDelegatedKeys(element, context.Ancestors):
		return "The element is a Tab stop and a container above it handles keys."
	case repeatsAncestorKeys(element, context):
		return "A Tab stop around the element runs the same action on Enter or Space."
	case holdsSharedConditionButton(element, context, ancestors) && !skipsButtonClicks(element, context):
		return "The wrapper acts only while it holds a button without a handler of its own, whose keyboard activation reaches the wrapper."
	case marksOwnersCursor(element, context.Document):
		return "The list is told which option is current, so whoever owns that index can move it with the keyboard."
	case movesFocusToField(element, context.Document):
		return "The handler only moves focus to the field inside, which the Tab key already does."
	case servesOnlyControls(handlerBody(context, clickHandlerName(element, context.Document))):
		return "The handler ignores clicks outside links and buttons, which a keyboard already activates."
	case servesDelegatedControls(element, context):
		return "The handler acts only when the click landed on a button or link inside the element, which a keyboard already activates."
	case forwardsClick(element, context, ancestors):
		return "The handler only clicks a control inside the element, which keyboard users can reach."
	case holdsRenderedButton(element, ancestors) && !skipsButtonClicks(element, context):
		return "A component inside the wrapper renders a native button, whose keyboard activation reaches the wrapper."
	case escapeRepeatsDismissal(element, context):
		return "The Escape key handler calls the same function as this backdrop."
	case repeatsInnerCustomButton(element, context):
		return "A button inside the element is a Tab stop and runs the same action on Enter; the element only widens its mouse area."
	case onlyClearsSelection(element, context.Document):
		return "The handler only clears the selection made in the content it surrounds."
	}
	if reason := sameCallControl(element, context); reason != "" {
		return reason
	}
	return clickOnlyHandling(element, context)
}
