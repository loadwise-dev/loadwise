package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// otherControlDoesIt explains a click that a keyboard control beside or inside the element already offers.
func otherControlDoesIt(element *template.MarkupElement, context *RuleContext) string {
	switch {
	case holdsBubblingChoice(element, context):
		return "The element holds a checkbox, radio button or switch for the state the click works with. Activating it from the keyboard sends a click that reaches the element."
	case anotherControlSetsState(element, context):
		return "A native button or checkbox next to or inside the element changes the same state from the keyboard."
	}
	if reason := escapeRunsBackdrop(element, context); reason != "" {
		return reason
	}
	if reason := bubblesFromControl(element, context); reason != "" {
		return reason
	}
	switch {
	case widensInnerChoice(element, context):
		return widenedChoiceReason
	case repeatsListedCall(element, context):
		return listedCallReason
	}
	return ""
}

// The checkbox, radio and switch components of widely used kits render a control whose click bubbles. Kits that stop
// that click or draw the control without one are left out.
var bubblingChoiceName = regexp.MustCompile(`^(?:a-checkbox|a-radio|a-switch|v-checkbox|v-radio|v-switch)$`)

// Names that a library and the project itself may both use.
var plainChoiceName = regexp.MustCompile(`^(?:Checkbox|Radio|Switch)$`)

// The attributes that give a choice its state.
var choiceBindings = []string{"checked", "modelvalue", "model-value", "value"}

// The whole handler is one call of a named function, possibly inside an arrow that passes on the item.
var oneItemCall = regexp.MustCompile(`^(?:\(?\s*[\w$]*\s*\)?\s*=>\s*)?(?:this\.)?([A-Za-z_$][\w$]*)\(([^()]*)\)\s*;?$`)

// One item's state in a collection: `checked[item.id]`, `selected.has(row)`.
var collectionLookup = regexp.MustCompile(`^(?:this\.)?(?:state\.)?([A-Za-z_$][\w$]*)(?:\[\s*([A-Za-z_$][\w$]*)[\w$.]*\s*\]|\.(?:has|includes)\(\s*([A-Za-z_$][\w$]*)[\w$.]*\s*\))$`)
var looksAtTarget = regexp.MustCompile(`\.(?:target|srcElement)\b|composedPath`)

// holdsBubblingChoice: a choice that handles nothing itself only lets the click reach the element. The element has to
// hand the choice's own item to a function that works with the collection the choice reads, or activating the choice
// would change something else on the way.
func holdsBubblingChoice(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	click := template.AttributeNamed(element, "onclick")
	// A modifier or a second click binding changes which clicks get through.
	if click == nil || len(clickModifiers(click, document)) > 0 || hasOtherEvent(element, click) {
		return false
	}
	call := oneItemCall.FindStringSubmatch(strings.TrimSpace(handlerSource(document, click)))
	if call == nil {
		return false
	}
	code := handlerBody(context, call[1])
	if code == "" || looksAtTarget.MatchString(code) {
		return false
	}
	var search func(part *template.MarkupElement, path []*template.MarkupElement) bool
	search = func(part *template.MarkupElement, path []*template.MarkupElement) bool {
		inside := append(path[:len(path):len(path)], part)
		return slices.ContainsFunc(part.Children, func(child *template.MarkupElement) bool {
			if template.HasAttribute(child, "onclick") || !alwaysRenders(child, part, document) {
				return false
			}
			if isBubblingChoice(child) {
				return showsHandledItem(call[2], code, child, document) && reachableChoice(child, inside, document) &&
					(!plainChoiceName.MatchString(child.TagName) || comesFromPackage(child, context) || rendersNativeChoice(child, context))
			}
			return child.IsIntrinsic && !child.HasSpreadAttributes && isShownWith(child, document) && search(child, inside)
		})
	}
	return search(element, context.Ancestors)
}

func isBubblingChoice(element *template.MarkupElement) bool {
	if element.TagName == "input" {
		return template.IsStaticValue(element, "type", "checkbox") || template.IsStaticValue(element, "type", "radio")
	}
	return bubblingChoiceName.MatchString(element.TagName) || plainChoiceName.MatchString(element.TagName)
}

func reachableChoice(choice *template.MarkupElement, path []*template.MarkupElement, document *template.MarkupDocument) bool {
	handles := slices.ContainsFunc(choice.Attributes, func(attribute *template.MarkupAttribute) bool {
		return strings.HasPrefix(attribute.Name, "on")
	})
	return !handles && !choice.HasSpreadAttributes && canDelegateActivation(choice, path) && !hiddenByClass(choice) &&
		!outOfKeyboardReach(choice, document) && !onlyDrawsChoice(choice, document)
}

// alwaysRenders accepts an unconditional child, and the two halves of a Vue `v-if` / `v-else` pair of choices, one of
// which always shows.
func alwaysRenders(child, parent *template.MarkupElement, document *template.MarkupDocument) bool {
	if !child.IsConditional {
		return true
	}
	if !strings.HasSuffix(document.File, ".vue") || !isBubblingChoice(child) {
		return false
	}
	position := slices.Index(parent.Children, child)
	other := position + 1
	if vueElse.MatchString(writtenOpeningTag(child, document)) {
		other = position - 1
	}
	if other < 0 || other >= len(parent.Children) || !isBubblingChoice(parent.Children[other]) {
		return false
	}
	first, second := parent.Children[min(position, other)], parent.Children[max(position, other)]
	return renderDirective.MatchString(writtenOpeningTag(first, document)) && vueElse.MatchString(writtenOpeningTag(second, document))
}

var vueElse = regexp.MustCompile(`\sv-else[\s/>]`)

func writtenOpeningTag(element *template.MarkupElement, document *template.MarkupDocument) string {
	return angularOpeningTag.FindString(template.TextFrom(document, element.Line, element.Column))
}

func showsHandledItem(arguments, code string, choice *template.MarkupElement, document *template.MarkupDocument) bool {
	return slices.ContainsFunc(choice.Attributes, func(attribute *template.MarkupAttribute) bool {
		if !slices.Contains(choiceBindings, attribute.Name) || attribute.Value.Kind != template.MarkupValueDynamic {
			return false
		}
		lookup := collectionLookup.FindStringSubmatch(strings.TrimSpace(template.WrittenValue(document, attribute)))
		return lookup != nil && mentionsName(arguments, lookup[2]+lookup[3]) && mentionsName(code, lookup[1])
	})
}
