package coreautofocus

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// `<Key {...position} />` renders the button its component writes whatever the props say, as long as that button takes
// neither its Tab stop nor its state from them.

func holdsPassedButton(element *template.MarkupElement, context *RuleContext) bool {
	return rendersInside(element, context.Ancestors, context.Document, func(part *template.MarkupElement, path []*template.MarkupElement) bool {
		return !part.IsIntrinsic && part.HasSpreadAttributes && canDelegateActivation(part, path) && rendersPlainButton(part.TagName, context)
	})
}

type plainButtonKey struct{ component string }

var drawnMarkup = regexp.MustCompile(`(?:\breturn\b|=>)\s*\(?\s*(<[\w.]*)`)

// Anything here can take the button out of reach, keep its click or draw something else.
var changesButton = regexp.MustCompile(`\bdisabled\b|\btabIndex\b|\{\s*\.\.\.|\bhidden\b|\binert\b`)

// rendersPlainButton reads the component's declaration: its only markup is a native button that is always usable.
func rendersPlainButton(component string, context *RuleContext) bool {
	return context.Document.Memo(plainButtonKey{component}, func() any {
		source := declaredComponent(context.Document.Text, component)
		if source == "" {
			source = declaredComponent(importedSource(component, context), component)
		}
		returned := drawnMarkup.FindAllStringSubmatchIndex(source, -1)
		if len(returned) != 1 || source[returned[0][2]:returned[0][3]] != "<button" || strings.Contains(source, "stopPropagation") ||
			branchWord.MatchString(source[:returned[0][0]]) {
			return false
		}
		tag := source[returned[0][2]:]
		return !changesButton.MatchString(tag[:contentStart(tag)])
	}).(bool)
}
