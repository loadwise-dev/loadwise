package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// The steps of a wizard often share one form, each in an `@if` block of its own. A step without fields has nothing in which
// Enter could press its button.

// `@if (step === 2)`, also as `@else if`.
var stepCondition = regexp.MustCompile(`\bif\s*\(\s*([\w$.]+(?:\(\))?)\s*===?\s*(\d+|'[^']*'|"[^"]*")\s*\)$`)

// Text after the last tag or brace belongs to the header of the block that opens next.
var blockSeparator = regexp.MustCompile(`[{}]`)

var outletBinding = regexp.MustCompile(`\bng(?:Template|Component)Outlet\b`)

// standsWithoutFields is true when every field of the form belongs to another step than the button. A form that shows no
// field at all may get them from elsewhere.
func standsWithoutFields(button, form *template.MarkupElement, document *template.MarkupDocument) bool {
	var steps map[string]string
	for _, control := range template.WalkElements(form.Children) {
		if !mayHoldField(control, document) {
			continue
		}
		if steps == nil {
			steps = stepsAround(button, form, document)
		}
		// Nothing excludes the fields around a button outside every step.
		if len(steps) == 0 || !excludesStep(steps, stepsAround(control, form, document)) {
			return false
		}
	}
	return steps != nil
}

func mayHoldField(control *template.MarkupElement, document *template.MarkupDocument) bool {
	switch control.TagName {
	case "input":
		kind, _ := template.StaticAttributeText(control, "type")
		return !unlabelledInputTypes[strings.ToLower(kind)]
	case "select", "textarea", "ng-content", "ng-container", "ng-template":
		return true
	}
	// An outlet renders a template or component from elsewhere in its place.
	if outletBinding.MatchString(writtenTag.FindString(template.TextFrom(document, control.Line, control.Column))) {
		return true
	}
	return isComponentElement(control) || template.HasAttribute(control, "contenteditable")
}

// excludesStep: both elements wait for the same value to be something else.
func excludesStep(steps, others map[string]string) bool {
	for name, value := range steps {
		if other, found := others[name]; found && other != value {
			return true
		}
	}
	return false
}

// stepsAround are the comparisons that the open blocks between the form and the element make.
func stepsAround(element, form *template.MarkupElement, document *template.MarkupDocument) map[string]string {
	rest := template.TextFrom(document, form.Line, form.Column)
	after := template.TextFrom(document, element.Line, element.Column)
	if len(after) > len(rest) {
		return nil
	}
	written := blockNoise.ReplaceAllString(rest[:len(rest)-len(after)], " ")
	var open []string
	start := 0
	for _, brace := range blockSeparator.FindAllStringIndex(written, -1) {
		header := strings.TrimSpace(written[start:brace[0]])
		start = brace[1]
		if written[brace[0]] == '{' {
			open = append(open, header)
		} else if len(open) > 0 {
			open = open[:len(open)-1]
		}
	}
	steps := map[string]string{}
	for _, header := range slices.Backward(open) {
		if condition := stepCondition.FindStringSubmatch(header); condition != nil {
			steps[condition[1]] = strings.Trim(condition[2], `'"`)
		}
	}
	return steps
}
