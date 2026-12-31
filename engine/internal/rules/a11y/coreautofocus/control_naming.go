package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// controlNaming is what the source shows about the name of a control that the keyboard reaches.
type controlNaming int

const (
	// showsNoName: a screen reader announces nothing for the action, and no finding says so.
	showsNoName controlNaming = iota
	hasName
	// lacksReportedName: the control has a finding of its own for the missing name.
	lacksReportedName
	// drawsOwnContent: a component of which this file shows neither the content nor the name.
	drawsOwnContent
)

// A component that writes a fixed name for its control.
var namesItself = regexp.MustCompile(`\b(?:aria-label|title)=(?:"[^"]+"|'[^']+'|\{\s*[\w$.]*\bt\()`)

func namingOf(control *template.MarkupElement, path []*template.MarkupElement, context *RuleContext) controlNaming {
	if saysWhatItDoes(control, path, context.Document) {
		return hasName
	}
	if control.IsIntrinsic {
		if reportsMissingName(control, path, context) {
			return lacksReportedName
		}
		return showsNoName
	}
	source := drawnSource(control, context)
	switch {
	case namesItself.MatchString(source):
		return hasName
	case source == "" && hidesItsContent(control, context.Document):
		return drawsOwnContent
	}
	return showsNoName
}

// reportsMissingName asks the rules for names about the control.
func reportsMissingName(control *template.MarkupElement, path []*template.MarkupElement, context *RuleContext) bool {
	// A control that may be missing has to do better to stand for the click.
	if control.IsConditional {
		return false
	}
	if control.TagName == "button" {
		alone := *context
		alone.Ancestors = path
		return slices.ContainsFunc(ButtonMissingName(control, &alone), func(finding *rule.Finding) bool {
			return finding.String("contextualReason") == ""
		})
	}
	// The rule for form labels leaves out what may render elsewhere, and a field whose id a parent may name.
	isPlain := func(step *template.MarkupElement) bool {
		return step.IsIntrinsic && !step.IsConditional && step.TagName != "slot" && step.TagName != "label"
	}
	return control.TagName == "input" && isPlain(control) && !template.HasAttribute(control, "id") && !control.HasSpreadAttributes &&
		!context.IncludesOtherTemplates && !slices.ContainsFunc(path, func(step *template.MarkupElement) bool { return !isPlain(step) })
}

// hidesItsContent: nothing is handed to the component that would tell what it draws. An icon tells that it draws one, and
// an id that a label was meant to name it.
func hidesItsContent(control *template.MarkupElement, document *template.MarkupDocument) bool {
	if isChoiceComponent(control) || isBubblingChoice(control) {
		return !template.HasAttribute(control, "id")
	}
	events := 0
	for _, attribute := range control.Attributes {
		if strings.Contains(attribute.Name, "icon") {
			return false
		}
		if strings.HasPrefix(attribute.Name, "on") {
			events++
		}
	}
	// A second event means that activating the component does more than the click.
	return events == 1 && !control.HasSpreadAttributes && writtenEmpty(control, document)
}
