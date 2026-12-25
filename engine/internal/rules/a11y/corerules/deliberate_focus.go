package corerules

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocus"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// deliberateFocusReason says why a hidden control is focusable on purpose or only while nobody can reach it, "" when
// neither shows.
func deliberateFocusReason(element *template.MarkupElement, context *RuleContext) string {
	switch {
	case isFocusSentinel(element, context.Document):
		return "This empty element is a focus guard: as soon as Tab reaches it, its focus handler moves focus on, so nobody stays on it."
	case scriptedBootstrapModal(element, context):
		return "This appears to be a closed Bootstrap dialog that a script opens. Bootstrap removes aria-hidden while the dialog is shown."
	}
	return ""
}

// isFocusSentinel accepts an element that holds nothing, offers no action and reacts only to receiving focus.
func isFocusSentinel(element *template.MarkupElement, document *template.MarkupDocument) bool {
	return (element.TagName == "div" || element.TagName == "span") && coreautofocus.IsWrittenEmpty(element, document) &&
		handlesEvent(element, "focus") && !handlesEvent(element, "click")
}

// handlesEvent also knows the directives a template library writes in a plain HTML file, which the parser keeps as written.
func handlesEvent(element *template.MarkupElement, event string) bool {
	return slices.ContainsFunc([]string{"on", "on:", "@", "v-on:", "x-on:"}, func(prefix string) bool {
		return template.HasAttribute(element, prefix+event)
	})
}

// scriptedBootstrapModal covers the dialog without a data-bs-dismiss button. Its tabindex, its data-bs options and the
// nesting of modal, modal-dialog and modal-content together are Bootstrap's own contract.
func scriptedBootstrapModal(element *template.MarkupElement, context *RuleContext) bool {
	if hasStaticAriaHidden(element) {
		return false
	}
	for index, ancestor := range context.Ancestors {
		if !hasStaticAriaHidden(ancestor) {
			continue
		}
		path := context.Ancestors[index:]
		return len(path) > 2 && writtenModal(ancestor, context.Document) && hasClassToken(path[1], "modal-dialog") && !hasOpenStateClass(path[1]) &&
			slices.ContainsFunc(path[2:], func(inner *template.MarkupElement) bool { return hasClassToken(inner, "modal-content") }) &&
			!slices.ContainsFunc(path[1:], hasStaticAriaHidden)
	}
	return false
}

func writtenModal(root *template.MarkupElement, document *template.MarkupDocument) bool {
	if modalRootClass(root) != "modal" {
		class := template.AttributeNamed(root, "class")
		if class == nil || class.Value.Kind != dynamicValueKind || root.HasSpreadAttributes ||
			!strings.Contains(template.WrittenValue(document, class), `"modal`) {
			return false
		}
	}
	return slices.ContainsFunc(root.Attributes, func(attribute *template.MarkupAttribute) bool {
		return strings.HasPrefix(attribute.Name, "data-bs-") && attribute.Name != "data-bs-show"
	})
}

// The parts of the viewer page that ships with PDF.js. Copies keep these ids, which its scripts look up, all of
// them together so a page that borrows a few ids is not taken for a copy. Recent releases
// dropped the sidebar container; the print container is there in old and new ones.
var pdfViewerIDs = []string{
	`id="outerContainer"`, `id="mainContainer"`, `id="viewerContainer"`,
	`id="toolbarContainer"`, `id="findbar"`, `id="secondaryToolbar"`,
}
var pdfViewerPanels = []string{`id="sidebarContainer"`, `id="printContainer"`}

type pdfViewerKey struct{}

// copiedViewerReason covers the PDF.js viewer, whose tab order its authors number throughout. A server template can
// hold the copy too, so the page only has to be an HTML file.
func copiedViewerReason(document *template.MarkupDocument) string {
	copied := document.Memo(pdfViewerKey{}, func() any {
		hasID := func(id string) bool { return strings.Contains(document.Text, id) }
		return plainHtmlFile.Test(document.File) && !slices.ContainsFunc(pdfViewerIDs, func(id string) bool { return !hasID(id) }) &&
			slices.ContainsFunc(pdfViewerPanels, hasID)
	}).(bool)
	if copied {
		return "This is a copy of the PDF.js viewer page, whose markup and tab order come from that project."
	}
	return ""
}
