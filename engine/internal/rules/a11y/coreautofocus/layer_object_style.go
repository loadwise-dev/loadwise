package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A React component often keeps its styles in one object, `style={styles.overlay}` or `style={this.styles.overlay}`.
var styleMember = regexp.MustCompile(`^\{?\s*(?:this\.)?([\w$]+)\.([\w$]+)\s*\}?$`)

// The part covers everything, unlike a bar that is only fixed to the top.
var fullStyle = regexp.MustCompile(`(?:^|[^\w-])(?:inset|bottom)['"]?\s*:\s*['"]?0|(?:^|[^\w-])height['"]?\s*:\s*['"]100(?:%|d?vh)`)

type layerStyleKey struct{ style string }

// namesLayerStyle reports that the style is written once in such an object and stretches the element over the page.
func namesLayerStyle(style string, context *RuleContext) bool {
	member := styleMember.FindStringSubmatch(strings.TrimSpace(style))
	if member == nil {
		return false
	}
	return context.Document.Memo(layerStyleKey{member[0]}, func() any {
		written := writtenMember(context.Document.Text, member[1], member[2])
		return fixedStyle.MatchString(written) && edgeStyle.MatchString(written) && fullStyle.MatchString(written)
	}).(bool)
}

// writtenMember is the text of `member: {...}` in the only object that is written under the name.
func writtenMember(text, object, member string) string {
	objects := regexp.MustCompile(`(?:^|[^\w$.])`+regexp.QuoteMeta(object)+`\s*(?::[^=;{}()]*)?[:=]\s*\{`).FindAllStringIndex(text, 2)
	if len(objects) != 1 {
		return ""
	}
	inside := enclosedArguments(text[objects[0][1]:])
	members := regexp.MustCompile(`(?:^|[^\w$.])`+regexp.QuoteMeta(member)+`['"]?\s*:\s*\{`).FindAllStringIndex(inside, 2)
	if len(members) != 1 {
		return ""
	}
	return enclosedArguments(inside[members[0][1]:])
}

// How many plain parts are looked through between a layer and the panel it holds.
const panelDepth = 2

// holdsPanelDeeper accepts a panel that stops its own clicks inside parts that only place it.
func holdsPanelDeeper(element *template.MarkupElement, context *RuleContext) bool {
	part := element
	for range panelDepth {
		if len(part.Children) != 1 || rendersOtherContent(part, context.Document) {
			return false
		}
		if part = part.Children[0]; onlyStopsClicks(part, context) {
			return true
		}
		if part.TagName != "div" || template.HasAttribute(part, "onclick") {
			return false
		}
	}
	return slices.ContainsFunc(part.Children, func(child *template.MarkupElement) bool { return onlyStopsClicks(child, context) })
}

// onlyStopsClicks also reads the named function that stops the click.
func onlyStopsClicks(part *template.MarkupElement, context *RuleContext) bool {
	click := template.AttributeNamed(part, "onclick")
	if click == nil || isButton(part) {
		return false
	}
	if keepsItsClicks(part, context.Document) {
		return true
	}
	body := onlyBody(context, clickHandlerName(part, context.Document))
	_, inside, _ := strings.Cut(body, "{")
	return stopsClick.MatchString(inside) && !strings.Contains(strings.TrimSuffix(strings.TrimSpace(inside), ";"), ";") && !mayDecide.MatchString(inside)
}
