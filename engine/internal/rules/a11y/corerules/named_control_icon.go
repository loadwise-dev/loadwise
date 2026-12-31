package corerules

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocus"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const namedControlReason = "The control around this image has its own accessible name, which assistive technology announces. Check that the image adds nothing to that name."

// Controls that take their name from their content.
var contentNamedRoles = []string{"button", "checkbox", "link", "menuitem", "menuitemcheckbox", "menuitemradio", "option", "radio", "switch", "tab", "treeitem"}

func isContentNamedControl(element *template.MarkupElement) bool {
	return element.TagName == "button" || element.TagName == "summary" || element.TagName == "a" && template.HasAttribute(element, "href") ||
		slices.Contains(contentNamedRoles, template.ExplicitRole(element))
}

// isInsideNamedControl reports whether the nearest control around the icon has a name that does not come from the icon.
func isInsideNamedControl(icon *template.MarkupElement, context *RuleContext) bool {
	index := lastIndexFunc(context.Ancestors, isContentNamedControl)
	if index < 0 || holdsTabStop(context.Ancestors, index+1, icon) {
		return false
	}
	control, document := context.Ancestors[index], context.Document
	return certainlyLabels(control, "aria-label", document) || certainlyLabels(control, "title", document) ||
		coreautofocus.LabelledByMaySupplyName(control, context.DocumentReference().DocumentIds) ||
		!hidesSomeText(control) && coreautofocus.WritesTextBeside(control, icon, document)
}

func certainlyLabels(control *template.MarkupElement, name string, document *template.MarkupDocument) bool {
	label := template.AttributeNamed(control, name)
	return label != nil && !control.HasSpreadAttributes && template.MaySupplyName(control, name) &&
		(label.Value.Kind == template.MarkupValueStatic || !uncertainLabel.MatchString(template.WrittenValue(document, label)))
}

// hidesSomeText: text that is hidden from assistive technology names nothing, so the name of the control is unproven.
func hidesSomeText(control *template.MarkupElement) bool {
	return slices.ContainsFunc(template.WalkElements(control.Children), func(part *template.MarkupElement) bool {
		return template.HasAttribute(part, "hidden") || template.HasAttribute(part, "aria-hidden") && part.TagName != "svg"
	})
}
