package coreautofocus

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// keyboardOffer is a control the keyboard can use, with the handler that runs when it does.
type keyboardOffer struct {
	control *template.MarkupElement
	// path leads from the document's root to the control's parent.
	path    []*template.MarkupElement
	written string
	// guard is the state the handler asks for before it acts, "" when it always acts.
	guard string
	// Every step of the path and the control from this index on is shown, or is rendered without a condition.
	shownFrom, unguardedFrom int
	// reachable is false for a control whose computed `disabled` still has to be compared with the click.
	reachable bool
}

type keyboardOffersKey struct{}

// keyboardOffers groups the document's controls by what they call. Comparing every clickable element with every
// control takes seconds on a page with a thousand rows, so each element only looks at the controls with its own calls.
func keyboardOffers(document *template.MarkupDocument) map[string][]*keyboardOffer {
	return document.Memo(keyboardOffersKey{}, func() any {
		offers := map[string][]*keyboardOffer{}
		var collect func(elements, path []*template.MarkupElement, shownFrom, unguardedFrom int)
		collect = func(elements, path []*template.MarkupElement, shownFrom, unguardedFrom int) {
			for _, element := range elements {
				shown, unguarded := shownFrom, unguardedFrom
				if !isShownWith(element, document) {
					shown = len(path) + 1
				}
				if element.IsConditional || isSolidBranch(element, document) {
					unguarded = len(path) + 1
				}
				if shown <= len(path) {
					addOffers(offers, document, keyboardOffer{control: element, path: path, shownFrom: shown, unguardedFrom: unguarded})
				}
				if len(element.Children) > 0 {
					collect(element.Children, append(path[:len(path):len(path)], element), shown, unguarded)
				}
			}
		}
		collect(document.Roots, nil, 0, 0)
		return offers
	}).(map[string][]*keyboardOffer)
}

// Solid writes a condition as a component, so the parser does not mark what stands in one.
func isSolidBranch(element *template.MarkupElement, document *template.MarkupDocument) bool {
	return (element.TagName == "Show" || element.TagName == "Match") && strings.Contains(document.Text, "solid-js")
}

// Names a project's own button component gives the event it sends for its button's click.
var buttonEvents = []string{"onbuttonclick", "onclicked", "onbtnclick", "onpressed"}

func addOffers(offers map[string][]*keyboardOffer, document *template.MarkupDocument, offer keyboardOffer) {
	control := offer.control
	if !nativeControlTags[control.TagName] && control.IsIntrinsic {
		return
	}
	names := activationNamesOf(control)
	if isButton(control) && !control.IsIntrinsic {
		names = append(slices.Clone(names), buttonEvents...)
	}
	names = slices.DeleteFunc(slices.Clone(names), func(name string) bool { return !template.HasAttribute(control, name) })
	if len(names) == 0 {
		return
	}
	reachable := withoutComputedTabindex(control)
	offer.reachable = isKeyboardControl(reachable, offer.path)
	if !offer.reachable && !isKeyboardControl(withoutComputedDisabled(reachable), offer.path) {
		return
	}
	for _, name := range names {
		attribute := template.AttributeNamed(control, name)
		if guardedVueClick.MatchString(template.TextFrom(document, attribute.Line, attribute.Column)) {
			continue
		}
		offer.written = handlerSource(document, attribute)
		var calls string
		if calls, offer.guard = guardedCalls(offer.written); calls != "" {
			activated := offer
			offers[calls] = append(offers[calls], &activated)
		}
	}
}

// rendersBeside reports that nothing between the control and the nearest part around both can hide or leave it out.
func (offer *keyboardOffer) rendersBeside(ancestors []*template.MarkupElement, document *template.MarkupDocument) bool {
	shared := 0
	for shared < min(len(offer.path), len(ancestors)) && offer.path[shared] == ancestors[shared] {
		shared++
	}
	if shared == 0 {
		// A template is one component, so its other root elements share the handler's scope. JSX roots need not.
		root := offer.control
		if len(offer.path) > 0 {
			root = offer.path[0]
		}
		if isScriptFile(document.File) || slices.Contains(ancestors, root) {
			return false
		}
	}
	return offer.shownFrom <= shared && offer.unguardedFrom <= shared
}
