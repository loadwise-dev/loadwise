package coreautofocus

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// Several components of one file often give their handlers the same name, and a prop can have the name of a function
// that another component declares. A reason that reads the handler has to read the one this element runs.

type componentHandlersKey struct{ start int }

// declaredHandler is where a component declares a name first and how often it does.
type declaredHandler struct {
	header []int
	count  int
}

// componentHandlers collects what the component starting at the offset declares, once for all its elements.
func componentHandlers(document *template.MarkupDocument, start, end int) map[string]declaredHandler {
	return document.Memo(componentHandlersKey{start}, func() any {
		handlers := map[string]declaredHandler{}
		seen := map[int]bool{}
		for _, pattern := range []*regexp.Regexp{declaration, methodHeader} {
			for _, header := range pattern.FindAllStringSubmatchIndex(document.Text[start:end], -1) {
				if seen[header[4]] {
					continue
				}
				seen[header[4]] = true
				name := document.Text[start+header[4] : start+header[5]]
				known := handlers[name]
				if known.count == 0 {
					known.header = header
				}
				known.count++
				handlers[name] = known
			}
		}
		return handlers
	}).(map[string]declaredHandler)
}

// ownHandlerBody is what the named handler of the element does: declared once in its component, or once at the left
// margin of the file and not hidden by a prop of the same name. It is "" when that cannot be told.
func ownHandlerBody(element *template.MarkupElement, name string, context *RuleContext) string {
	document := context.Document
	if name == "" || !isScriptFile(document.File) {
		return onlyBody(context, name)
	}
	start, end := componentAround(element, document)
	component := document.Text[start:end]
	if own := componentHandlers(document, start, end)[name]; own.count > 0 {
		if own.count > 1 {
			return ""
		}
		return bodyAt(component, own.header)
	}
	shared, found := declarations(document)[name]
	if !found || shared[2] != shared[3] || takesProp(component, name) {
		return ""
	}
	return onlyBody(context, name)
}

// takesProp reports `{ name }` taken out of the parameter or out of any object in the component.
func takesProp(component, name string) bool {
	return strings.Contains(component, name) &&
		regexp.MustCompile(`\{[^{}();]*\b`+regexp.QuoteMeta(name)+`\b[^{}();]*\}\s*(?:=[^=>]|:|\)\s*(?:=>|\{|:))`).MatchString(component)
}
