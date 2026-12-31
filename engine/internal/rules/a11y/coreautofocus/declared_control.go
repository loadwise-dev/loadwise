package coreautofocus

import (
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// The name of a component is a claim, which its own code settles where that code can be read.

// componentSource is the component's declaration, in this file or the one it is imported from by a relative path.
func componentSource(component string, context *RuleContext) string {
	if source := declaredComponent(context.Document.Text, component); source != "" {
		return source
	}
	return declaredComponent(importedSource(component, context), component)
}

var linkButtonMarkup = regexp.MustCompile(`<(?:a|button|[\w.]*(?:Link|Button))\b|\bstyled(?:\.(?:a|button)\b|\(\s*\w*(?:Link|Button)\s*\))`)

type linkButtonKey struct{}

// isLinkButton accepts a link drawn as a button that is told where to lead. A longer name can say that it does
// something else with the address, as `CopyLinkButton` does.
func isLinkButton(part *template.MarkupElement, context *RuleContext) bool {
	if part.IsIntrinsic || part.TagName != "LinkButton" || !hasAnyAttribute(part, []string{"href", "to"}) {
		return false
	}
	return context.Document.Memo(linkButtonKey{}, func() any {
		source := componentSource(part.TagName, context)
		return source == "" || linkButtonMarkup.MatchString(source)
	}).(bool)
}

var nativeChoice = regexp.MustCompile(`<input\b[^<]*\btype=\{?['"](?:checkbox|radio)['"]`)

// What keeps the click or the keyboard away from the input, or shows the input only at times.
var withheldChoice = regexp.MustCompile(`stopPropagation|preventDefault|tabIndex|readOnly|\binert\b|\b[hH]idden\b|display:\s*['"]none|(?:&&|\?|:)\s*\(?\s*<input\b`)
var returnedMarkup = regexp.MustCompile(`\breturn\s*\(?\s*(?:<|null\b)`)

type nativeChoiceKey struct{ component string }

// rendersNativeChoice reads a component of the project: it has to render a native checkbox or radio button whenever
// it renders, and let the click leave.
func rendersNativeChoice(choice *template.MarkupElement, context *RuleContext) bool {
	// Every row of a list asks about the same component.
	return context.Document.Memo(nativeChoiceKey{choice.TagName}, func() any {
		source := componentSource(choice.TagName, context)
		return nativeChoice.MatchString(source) && !withheldChoice.MatchString(source) && len(returnedMarkup.FindAllString(source, 2)) < 2
	}).(bool)
}
