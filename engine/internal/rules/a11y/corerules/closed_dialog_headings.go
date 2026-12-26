package corerules

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocus"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const closedDialogHeadingReason = "The heading this one is compared with is inside a dialog that the stylesheet hides, so it is not in the outline while the dialog is closed. Check the outline of the page without it."

var dialogWords = map[string]bool{"modal": true, "dialog": true, "popup": true, "overlay": true, "lightbox": true}

func isClosedDialog(element *template.MarkupElement, context *RuleContext) bool {
	id, _ := template.StaticAttributeText(element, "id")
	class, _ := template.StaticAttributeText(element, "class")
	for _, word := range classWord.FindAllString(id+" "+class, -1) {
		if dialogWords[strings.ToLower(word)] {
			return hiddenByPageStylesheet(element, context)
		}
	}
	return false
}

// explainHeadingsBehindClosedDialogs marks a skipped level that only a heading of a closed dialog gives rise to.
func explainHeadingsBehindClosedDialogs(context *RuleContext, root *template.MarkupElement, findings []*rule.Finding) {
	document := context.Document
	if len(findings) == 0 || !plainHtmlFile.Test(document.File) {
		return
	}
	insideDialog := map[template.LineColumn]bool{}
	omit := func(element *template.MarkupElement) bool {
		if !isClosedDialog(element, context) {
			return false
		}
		for _, inner := range template.WalkElements([]*template.MarkupElement{element}) {
			insideDialog[template.LineColumn{Line: inner.Line, Column: inner.Column}] = true
		}
		return true
	}
	remaining := map[template.LineColumn]bool{}
	for _, result := range coreautofocus.SkippedHeadingFindingsOmitting(document, root, omit) {
		remaining[template.LineColumn{Line: result.Line(), Column: result.Column()}] = true
	}
	if len(insideDialog) == 0 {
		return
	}
	for _, result := range findings {
		place := template.LineColumn{Line: result.Line(), Column: result.Column()}
		if !remaining[place] && !insideDialog[place] && result.String("contextualReason") == "" {
			result.Set("contextualReason", closedDialogHeadingReason)
		}
	}
}
