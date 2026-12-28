package coreautofocus

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// rowAlreadyOffers says which control of the same row or card gives keyboard users what the click does, "" when the
// source shows none.
func rowAlreadyOffers(element *template.MarkupElement, context *RuleContext) string {
	click := template.AttributeNamed(element, "onclick")
	handler := handlerSource(context.Document, click)
	// With `.self` or `.ctrl` the click of a control inside, or a plain Enter, does not run the handler.
	if handler == "" || guardedVueClick.MatchString(template.TextFrom(context.Document, click.Line, click.Column)) {
		return ""
	}
	statements := ownStatements(handler, context)
	switch {
	case followsRowLink(element, handler, statements, context):
		return "A link in the same row leads to the destination the handler navigates to."
	case forwardsClickToInnerControl(element, statements, context):
		return "The handler only clicks a button or link inside the element, which keyboard users can reach."
	case repeatsInnerToggle(element, handler, statements, context),
		// The call itself says what is switched, whatever the function it names goes on to do.
		repeatsInnerToggle(element, handler, ownCall(handler), context),
		repeatsListCheckbox(element, handler, context):
		return "A switch or checkbox inside the element makes the same change."
	case actsOnlyOnNativeControl(element, writtenHandlerStatements(handler), context):
		return "The handler acts only on a click of a native control inside the element, which Enter or Space on that control sends."
	case clicksFoundControl(element, statements, context):
		return "The handler only clicks a button it finds inside the element. Check that this button is shown and in Tab order."
	case opensOnlyInnerAnchor(element, context):
		return "The handler only opens the link found inside what was clicked, which keyboard users can follow themselves."
	case bubblesFromPlaceholderLink(element, handler, context):
		return "A link inside the element stays on the page, so pressing Enter on it sends the click to this handler."
	case observesNavigation(element, handler, context):
		return "The element only holds links and tells its owner when one is followed; following it from the keyboard clicks the element too."
	case repeatsKeyedChild(element, context):
		return "A Tab stop inside the element runs the same call on Enter or Space."
	case repeatsTwinButton(element, handler, context):
		return "A native button that renders under the same condition has the same click handler."
	}
	return ""
}
