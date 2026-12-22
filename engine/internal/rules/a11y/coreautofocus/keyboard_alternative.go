package coreautofocus

import (
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

var buttonComponentName = regexp.MustCompile(`(?:Button|Btn|-button|-btn)(?:Base)?$`)

// A button component under its own name, such as `Button`, `VBtn` or `el-button`. A longer prefix (`CopyButton`,
// `CloseButton`) names an action the component performs itself.
var plainButtonName = regexp.MustCompile(`^(?:[A-Z][a-z0-9]?|N8n|[a-z]{1,3}-)?(?:Button|Btn|button|btn)(?:Base)?$`)
var linkComponentName = regexp.MustCompile(`^(?:Link|NuxtLink|RouterLink|nuxt-link|router-link)$`)

// A control with one of these acts on its own, so activating it need not do what the wrapper does.
var ownActionNames = append([]string{"onmousedown", "onpointerdown", "onkeydown", "onkeyup"}, activationHandlerNames...)

var rawHtmlAttributes = []string{"v-html", "innerhtml", "dangerouslysetinnerhtml"}

// isButtonOrLink accepts native buttons and links, and components whose name plainly says they render one.
func isButtonOrLink(element *template.MarkupElement) bool {
	if isButton(element) {
		return true
	}
	hasDestination := template.HasAttribute(element, "href") || template.HasAttribute(element, "to")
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
	lines := strings.Split(context.Document.Text, "\n")
	return func(element *template.MarkupElement) bool {
		if !(element.TagName == "button" || plainButtonName.MatchString(element.TagName)) || template.HasAttribute(element, "href") || template.HasAttribute(element, "to") {
			return false
		}
		return hasAnyAttribute(element, []string{"aria-label", "aria-labelledby", "title", "label"}) || !writtenEmpty(element, lines)
	}
}

// holdsOwnedControl reports whether the wrapper holds a matching control with no action of its own, which a keyboard
// user reaches. A component in between may handle the keys itself and an element with a click handler may stop the
// click, so neither is looked through.
func holdsOwnedControl(parent *template.MarkupElement, ancestors []*template.MarkupElement, matches func(*template.MarkupElement) bool) bool {
	for _, child := range parent.Children {
		if child.IsConditional || template.IsPossiblyHidden(child) || styleMayHide(child) {
			continue
		}
		if matches(child) {
			if !child.HasSpreadAttributes && !hasAnyAttribute(child, ownActionNames) && canDelegateActivation(child, ancestors) {
				return true
			}
			continue
		}
		// A slot's content is only the fallback for what the parent passes in.
		if child.IsIntrinsic && child.TagName != "slot" && !template.HasAttribute(child, "onclick") &&
			holdsOwnedControl(child, append(ancestors[:len(ancestors):len(ancestors)], child), matches) {
			return true
		}
	}
	return false
}

var queriesAnchor = regexp.MustCompile(`querySelector(?:<[^>]*>)?\(\s*['"]a(?:\[href\])?['"]\s*\)`)
var clicksIt = regexp.MustCompile(`\.click\(\s*\)`)

// forwardsToLink accepts a card whose handler, a function the file declares, only clicks the anchor the card holds.
func forwardsToLink(element *template.MarkupElement, ancestors []*template.MarkupElement, context *RuleContext) bool {
	lines := strings.Split(context.Document.Text, "\n")
	handler := handlerSource(lines, template.AttributeNamed(element, "onclick"))
	body := declaredBody(context.Document.Text, handler)
	isLink := func(child *template.MarkupElement) bool { return !isButton(child) && isButtonOrLink(child) }
	return queriesAnchor.MatchString(body) && clicksIt.MatchString(body) && holdsOwnedControl(element, ancestors, isLink)
}

var servesAnchors = regexp.MustCompile(`closest(?:\?\.)?\(\s*['"](?:a\b|:any-link)|(?:tagName|nodeName)\s*[!=]==?\s*['"]A['"]|HTMLAnchorElement|(?i:link|anchor)`)

// declaredBody is the text of the function or value the file declares under the name, up to the first closing brace
// at the start of a line; "" for any other handler.
func declaredBody(fileText string, name string) string {
	if !identifier.MatchString(name) {
		return ""
	}
	declaration := regexp.MustCompile(`\b(?:function|const|let)\s+` + regexp.QuoteMeta(name) + `\b`).FindStringIndex(fileText)
	if declaration == nil {
		return ""
	}
	body, _, _ := strings.Cut(fileText[declaration[0]:], "\n}")
	return body
}

// delegatesInnerLinks accepts the handler of a block of injected HTML that serves clicks on the anchors in it.
// Injected HTML alone is not enough: the same element may copy, zoom or start editing on any click.
func delegatesInnerLinks(element *template.MarkupElement, fileText string) bool {
	if !hasAnyAttribute(element, rawHtmlAttributes) {
		return false
	}
	handler := handlerSource(strings.Split(fileText, "\n"), template.AttributeNamed(element, "onclick"))
	return servesAnchors.MatchString(handler) || servesAnchors.MatchString(declaredBody(fileText, handler))
}

var classPrefix = regexp.MustCompile(`^(?:uno-|tw-)`)

// coversScreen reads the class list of a fixed layer over the whole viewport.
func coversScreen(element *template.MarkupElement) bool {
	classes, found := template.StaticAttributeText(element, "class")
	if !found {
		return false
	}
	has := map[string]bool{}
	for _, class := range strings.Fields(classes) {
		has[classPrefix.ReplaceAllString(class, "")] = true
	}
	stretched := has["inset-0"] || (has["top-0"] && has["left-0"] && (has["w-full"] || has["w-screen"]) && (has["h-full"] || has["h-screen"]))
	return has["fixed"] && stretched
}

var escapeKeyHandling = regexp.MustCompile(`['"]Esc(?:ape)?['"]|\.esc(?:ape)?\b|\buseEscape|\bonEscape`)
var closingWord = regexp.MustCompile(`(?i)close|dismiss`)
var clearedState = regexp.MustCompile(`\bset([A-Z]\w*)\(\s*false\s*\)|([A-Za-z_$][\w$]*)(?:\.value)?\s*=\s*false\b`)
var identifier = regexp.MustCompile(`^[A-Za-z_$][\w$]*$`)

// A tag that closes itself, or is closed with only blank space inside.
var emptyTag = regexp.MustCompile(`^<[\w.-]+(?:[^<>"'{}/]|/[^>]|"[^"]*"|'[^']*'|\{(?:[^{}]|\{(?:[^{}]|\{[^{}]*\})*\})*\}|=>)*?(?:/>|>\s*</)`)

func writtenEmpty(element *template.MarkupElement, lines []string) bool {
	if element.Line < 1 || element.Line > len(lines) || len(element.Children) > 0 {
		return false
	}
	first := lines[element.Line-1]
	rest := append([]string{first[min(max(element.Column-1, 0), len(first)):]}, lines[element.Line:]...)
	return emptyTag.MatchString(strings.Join(rest, "\n"))
}

// isClosableBackdrop accepts an empty screen-wide layer that closes something on click when the file shows another
// way to close it: an Escape handler, or a control a keyboard user can reach.
func isClosableBackdrop(element *template.MarkupElement, context *RuleContext) bool {
	if !coversScreen(element) {
		return false
	}
	lines := strings.Split(context.Document.Text, "\n")
	if !writtenEmpty(element, lines) {
		return false
	}
	if escapeKeyHandling.MatchString(context.Document.Text) {
		return true
	}
	handler := handlerSource(lines, template.AttributeNamed(element, "onclick"))
	for _, control := range template.WalkElements(context.Document.Roots) {
		if control != element && isButtonOrLink(control) && !template.IsPossiblyHidden(control) &&
			closesSame(control, handler, context.Document.Text, lines) {
			return true
		}
	}
	return false
}

// handlerSource is the handler's expression. The parser keeps it for JSX only, so a template's is read where the
// attribute is written.
func handlerSource(lines []string, attribute *template.MarkupAttribute) string {
	if attribute == nil {
		return ""
	}
	if attribute.HandlerText != "" || attribute.Line < 1 || attribute.Line > len(lines) {
		return attribute.HandlerText
	}
	line := lines[attribute.Line-1]
	written := writtenValue.FindStringSubmatch(line[min(max(attribute.Column-1, 0), len(line)):])
	if written == nil {
		return ""
	}
	return written[1] + written[2]
}

var writtenValue = regexp.MustCompile(`^[^\s=]+\s*=\s*(?:"([^"]*)"|'([^']*)')`)

// closesSame reports whether the control says it closes, repeats the backdrop's handler, or changes the state the
// backdrop clears, itself or through a function the file declares.
func closesSame(control *template.MarkupElement, backdropHandler string, fileText string, lines []string) bool {
	for _, name := range []string{"aria-label", "title"} {
		if label := template.AttributeNamed(control, name); label != nil &&
			closingWord.MatchString(label.Value.Text+handlerSource(lines, label)) {
			return true
		}
	}
	handler := handlerSource(lines, template.AttributeNamed(control, "onclick"))
	if handler == "" || backdropHandler == "" {
		return false
	}
	if handler == backdropHandler || closingWord.MatchString(handler) {
		return true
	}
	cleared := clearedState.FindStringSubmatch(backdropHandler)
	if cleared == nil {
		return false
	}
	// The control must be able to clear the state, so one that only sets it to true opens the layer instead.
	change := `\b` + regexp.QuoteMeta(cleared[2]) + `(?:\.value)?\s*=\s*(?:[^=\st]|t[^r])`
	if cleared[1] != "" {
		change = `\bset` + cleared[1] + `\(\s*(?:[^\st]|t[^r])`
	}
	if identifier.MatchString(handler) {
		change = `\b(?:const|let|function)\s+` + regexp.QuoteMeta(handler) + `\b[^;}]*?` + change
		return regexp.MustCompile(change).MatchString(fileText)
	}
	return regexp.MustCompile(change).MatchString(handler)
}

// otherKeyboardPath says why the keyboard may already reach what clicking the element does, "" when the source shows
// no such way.
func otherKeyboardPath(element *template.MarkupElement, context *RuleContext) string {
	ancestors := append(context.Ancestors[:len(context.Ancestors):len(context.Ancestors)], element)
	switch {
	case holdsOwnedControl(element, ancestors, isNamedButton(context)):
		return "The wrapper holds a button without a handler of its own, whose keyboard activation reaches the wrapper."
	case forwardsToLink(element, ancestors, context):
		return "The handler only clicks the link inside the wrapper, which keyboard users can reach."
	case delegatesInnerLinks(element, context.Document.Text):
		return "The handler serves the clicks of the links inside the injected HTML."
	case isClosableBackdrop(element, context):
		return "The element is an empty screen-wide backdrop and the file shows another close control or an Escape handler."
	}
	return ""
}
