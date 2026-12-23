package corerules

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// The unmodified wrapper has no opening class, focus target or state override.
func modalRootClass(element *template.MarkupElement) string {
	if element.TagName != "div" || element.HasSpreadAttributes || !hasStaticAriaHidden(element) {
		return ""
	}
	class, _ := template.StaticAttributeText(element, "class")
	id, _ := template.StaticAttributeText(element, "id")
	if strings.TrimSpace(id) == "" {
		return ""
	}
	switch class {
	case "modal fade", "modal fade text-dark", "modal fade text-light":
		class = "modal fade"
		if !template.IsStaticValue(element, "tabindex", "-1") {
			return ""
		}
	case "micromodal":
	default:
		return ""
	}
	for _, attribute := range element.Attributes {
		switch attribute.Name {
		case "id", "class", "aria-hidden", "style":
			continue
		}
		if class != "modal fade" || !bootstrapModalAttribute(element, attribute.Name) {
			return ""
		}
	}
	return class
}

func bootstrapModalAttribute(element *template.MarkupElement, name string) bool {
	switch name {
	case "tabindex", "aria-labelledby":
		return true
	case "role":
		return template.IsStaticValue(element, name, "dialog")
	case "data-bs-backdrop":
		return template.IsStaticValue(element, name, "true")
	}
	return false
}

// MayPreventTabFocus treats any inline style as potentially hiding the subtree.
// A single explicit display declaration on this wrapper can instead force it open.
func explicitlyDisplayedModal(element *template.MarkupElement) bool {
	style, ok := template.StaticAttributeText(element, "style")
	if !ok || modalRootClass(element) == "" {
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

func closedModalReason(element *template.MarkupElement, context *RuleContext) string {
	if hasStaticAriaHidden(element) || context.HasStylesheet {
		return ""
	}
	// Opening the modal cannot remove another aria-hidden on the same path.
	var modalPath []*template.MarkupElement
	for index, ancestor := range context.Ancestors {
		if hasStaticAriaHidden(ancestor) {
			if modalPath != nil || template.HasAttribute(ancestor, "style") {
				return ""
			}
			modalPath = context.Ancestors[index:]
		}
	}
	if len(modalPath) < 3 {
		return ""
	}
	class := modalRootClass(modalPath[0])
	if class == "micromodal" && microModalDialog(modalPath) {
		return "This appears to be a closed MicroModal dialog. Check that its controls stay out of the tab order until the dialog opens."
	}
	if class == "modal fade" && bootstrapModalDialog(modalPath) {
		return "This appears to be a closed Bootstrap dialog. Check that its controls stay out of the tab order until the dialog opens."
	}
	return ""
}

// Bootstrap 5 removes aria-hidden from the modal when showing it. Older
// data-dismiss handlers do not consistently manage that attribute.
func bootstrapModalDialog(path []*template.MarkupElement) bool {
	dialog, content := path[1], path[2]
	dialogClass, _ := template.StaticAttributeText(dialog, "class")
	contentClass, _ := template.StaticAttributeText(content, "class")
	if dialog.TagName != "div" || !bootstrapDialogClasses(dialogClass) || content.TagName != "div" || contentClass != "modal-content" {
		return false
	}
	if len(path) > 3 && path[3].TagName == "form" {
		content = path[3]
	}
	return someElement(content.Children, func(header *template.MarkupElement) bool {
		return template.IsStaticValue(header, "class", "modal-header") && someElement(header.Children, func(button *template.MarkupElement) bool {
			return button.TagName == "button" && !button.HasSpreadAttributes && !template.HasAttribute(button, "data-bs-target") &&
				template.IsStaticValue(button, "type", "button") &&
				template.IsStaticValue(button, "class", "btn-close") && template.IsStaticValue(button, "data-bs-dismiss", "modal")
		})
	})
}

// Only layout modifiers are inert with respect to visibility.
func bootstrapDialogClasses(class string) bool {
	tokens := strings.Fields(class)
	if len(tokens) == 0 || tokens[0] != "modal-dialog" {
		return false
	}
	for _, token := range tokens[1:] {
		switch token {
		case "modal-sm", "modal-lg", "modal-xl", "modal-dialog-centered", "modal-dialog-scrollable":
		default:
			return false
		}
	}
	return true
}

func microModalDialog(modalPath []*template.MarkupElement) bool {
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
