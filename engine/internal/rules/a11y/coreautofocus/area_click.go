package coreautofocus

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// Clicking anywhere on a page or a panel often shuts a menu that is open over it or drops what is selected in it. The
// area holds the page's own controls, so it is no control itself, and nobody would look for a button that covers it.

// How many controls make an element an area of the page rather than a button with parts.
const areaParts = 3

// One statement that empties what is selected or shown on top.
var emptiesChoice = regexp.MustCompile(`^(?:\([^()]*\)\s*=>\s*)?\{?\s*(?:[\w$]+\.)*(?:set\w*(?i:select|pick|focus|active)\w*\(\s*(?:null|undefined|\[\]|''|"")\s*\)|` +
	`\w*(?i:select|pick|focus|active)\w*\s*=\s*(?:null|undefined|\[\]))\s*;?\s*\}?$`)

func clearsFromArea(element *template.MarkupElement, handler string, context *RuleContext) bool {
	document := context.Document
	handler = strings.TrimSpace(handler)
	if len(element.Children) == 0 || !layoutTags[element.TagName] ||
		!emptiesChoice.MatchString(handler) && (!shutsShownPart(handler) || !closesSomething(handler, context, false)) {
		return false
	}
	if isLayer(element, context) || holdsPanel(element, document) || !startsWithPart(element, document) {
		return false
	}
	return areaControls(element.Children, document) >= areaParts
}

// Handlers a component is given, `onPick={...}` or `@pick="..."`.
var givenHandler = regexp.MustCompile(`\s(?:on[A-Z]\w*=|@[a-z][\w:.-]*=|v-on:|\([a-z][\w.]*\)=)`)

// areaControls counts what a user can work with: native controls, clickable elements and components that report what the
// user did. A component without a handler may only draw a part of one control.
func areaControls(parts []*template.MarkupElement, document *template.MarkupDocument) int {
	count := 0
	for _, part := range template.WalkElements(parts) {
		tag := document.Text[offsetOf(part, document):]
		tag = tag[:max(0, contentStart(tag))]
		if TabbableControls[part.TagName] || isButtonOrLink(part) || template.HasAttribute(part, "onclick") || !part.IsIntrinsic && givenHandler.MatchString(tag) {
			count++
		}
	}
	return count
}
