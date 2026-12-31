package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A template writes the key and the action in one attribute. Any other modifier, such as `.ctrl` or `.shift`,
// asks for more than Enter.
var enterBinding = regexp.MustCompile(`^(?:\(key(?:down|up)\.enter\)|(?:@|v-on:)key(?:down|up)\.enter(?:\.(?:prevent|stop))*)\s*=`)

// repeatsInnerCustomButton accepts the mouse area around an element that declares itself a button, is a Tab stop,
// leaves the click to the wrapper and has the wrapper's own expression on Enter. Two script functions are not
// compared: they may differ in their arguments, branches or earlier calls.
func repeatsInnerCustomButton(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	click := onOneLine(handlerSource(document, template.AttributeNamed(element, "onclick")))
	// `$event` is a mouse event for one and a key event for the other.
	if click == "" || strings.Contains(click, "$event") {
		return false
	}
	repeated := func(step *template.MarkupElement) bool { return isRepeated(step, document) }
	return rendersInside(element, context.Ancestors, document, func(part *template.MarkupElement, path []*template.MarkupElement) bool {
		within := path[len(context.Ancestors)+1:]
		if !isUnclickedTabStopButton(part) || !canDelegateActivation(part, path) ||
			// A repeated button may be absent, and its variables need not mean what the wrapper's do.
			repeated(part) || slices.ContainsFunc(within, repeated) || slices.ContainsFunc(within, mayStopClick) {
			return false
		}
		return slices.ContainsFunc(part.Attributes, func(key *template.MarkupAttribute) bool {
			return enterBinding.MatchString(template.TextFrom(document, key.Line, key.Column)) &&
				onOneLine(handlerSource(document, key)) == click
		})
	})
}

func isUnclickedTabStopButton(part *template.MarkupElement) bool {
	return part.IsIntrinsic && !part.HasSpreadAttributes && template.ExplicitRole(part) == "button" &&
		template.IsStaticValue(part, "tabindex", "0") && !template.HasAttribute(part, "onclick")
}

// The parser does not keep loop directives as attributes, so they are read where the tag is written.
var loopInOpeningTag = regexp.MustCompile(`^<[\w.-]+(?:[^<>"']|"[^"]*"|'[^']*')*?\s(?:v-for|\*ngFor)\s*=`)

func isRepeated(element *template.MarkupElement, document *template.MarkupDocument) bool {
	return loopInOpeningTag.MatchString(template.TextFrom(document, element.Line, element.Column))
}
