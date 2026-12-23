package corerules

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// The unmodified wrapper has no opening class, focus target or state override.
func microModalRoot(element *template.MarkupElement) bool {
	if element.TagName != "div" || element.HasSpreadAttributes || !hasStaticAriaHidden(element) {
		return false
	}
	class, _ := template.StaticAttributeText(element, "class")
	id, _ := template.StaticAttributeText(element, "id")
	if class != "micromodal" || strings.TrimSpace(id) == "" {
		return false
	}
	for _, attribute := range element.Attributes {
		switch attribute.Name {
		case "id", "class", "aria-hidden", "style":
		default:
			return false
		}
	}
	return true
}

// MayPreventTabFocus treats any inline style as potentially hiding the subtree.
// A single explicit display declaration on this wrapper can instead force it open.
func explicitlyDisplayedMicroModal(element *template.MarkupElement) bool {
	style, ok := template.StaticAttributeText(element, "style")
	if !ok || !microModalRoot(element) {
		return false
	}
	property, value, _ := strings.Cut(strings.TrimSuffix(strings.TrimSpace(style), ";"), ":")
	if !strings.EqualFold(strings.TrimSpace(property), "display") {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "block", "flex", "grid", "inline", "inline-block", "inline-flex", "inline-grid":
		return true
	}
	return false
}

func hiddenByClosedMicroModal(element *template.MarkupElement, context *RuleContext) bool {
	if hasStaticAriaHidden(element) || context.HasStylesheet {
		return false
	}
	// Opening the modal cannot remove another aria-hidden on the same path.
	var modalPath []*template.MarkupElement
	for index, ancestor := range context.Ancestors {
		if hasStaticAriaHidden(ancestor) {
			if modalPath != nil || !microModalRoot(ancestor) || template.HasAttribute(ancestor, "style") {
				return false
			}
			modalPath = context.Ancestors[index:]
		}
	}
	if len(modalPath) < 3 {
		return false
	}
	overlay, dialog := modalPath[1], modalPath[2]
	overlayClass, _ := template.StaticAttributeText(overlay, "class")
	if overlayClass != "modal__overlay" || !template.IsStaticValue(overlay, "tabindex", "-1") ||
		!template.IsStaticValue(dialog, "role", "dialog") || !template.IsStaticValue(dialog, "aria-modal", "true") {
		return false
	}
	return len(dialog.Children) != 0 && dialog.Children[0].TagName == "header" &&
		someElement(dialog.Children[0].Children, func(child *template.MarkupElement) bool {
			return child.TagName == "button" && template.HasAttribute(child, "data-micromodal-close")
		})
}
