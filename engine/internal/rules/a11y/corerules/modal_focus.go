package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// Class tokens that display a wrapper, added by a library on opening or written to override its stylesheet.
var openStateClasses = []string{"show", "in", "open", "is-open", "active", "visible", "is-visible", "d-block", "d-flex"}

// modalRootClass names the dialog library whose closed wrapper this is, or "". Both libraries hide the wrapper with
// their stylesheet and update its aria-hidden when they show it.
func modalRootClass(element *template.MarkupElement) string {
	if element.TagName != "div" || element.HasSpreadAttributes || !hasStaticAriaHidden(element) {
		return ""
	}
	if template.IsStaticValue(element, "class", "micromodal") {
		return micromodalRoot(element)
	}
	classes := classTokens(element)
	if hasOpenStateClass(element) || !slices.Contains(classes, "modal") || bindsVisibility(element) || slices.ContainsFunc(element.Attributes, opensModal) {
		return ""
	}
	return "modal"
}

func hasOpenStateClass(element *template.MarkupElement) bool {
	classes := classTokens(element)
	return slices.ContainsFunc(openStateClasses, func(state string) bool { return slices.Contains(classes, state) })
}

// opensModal is true for an attribute that says the wrapper is, or starts, open.
func opensModal(attribute *template.MarkupAttribute) bool {
	switch attribute.Name {
	case "aria-modal", "data-show", "data-bs-show":
		return true
	case "role":
		role, _ := template.ResolveRole(attribute)
		return role != "dialog" && role != "alertdialog"
	}
	return false
}

// The unmodified wrapper has no state override.
func micromodalRoot(element *template.MarkupElement) string {
	if id, _ := template.StaticAttributeText(element, "id"); strings.TrimSpace(id) == "" {
		return ""
	}
	for _, attribute := range element.Attributes {
		switch attribute.Name {
		case "id", "class", "aria-hidden", "style":
		default:
			return ""
		}
	}
	return "micromodal"
}

// A second class binding or a show directive can display the wrapper without touching aria-hidden.
func bindsVisibility(element *template.MarkupElement) bool {
	return slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		return attribute.Name != "class" && (strings.Contains(strings.ToLower(attribute.Name), "class") || attribute.Name == "v-show")
	})
}

func classTokens(element *template.MarkupElement) []string {
	class, _ := template.StaticAttributeText(element, "class")
	return strings.Fields(class)
}

func hasClassToken(element *template.MarkupElement, token string) bool {
	return slices.Contains(classTokens(element), token)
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

// A rule of the page's own stylesheet for the wrapper could keep it on screen.
var modalStyleRule = regexp.MustCompile(`\.(?:micro)?modal\s*(?:[{,:]|\.(?:fade)\b)`)

func closedModalReason(element *template.MarkupElement, context *RuleContext) string {
	if hasStaticAriaHidden(element) || (context.HasStylesheet && modalStyleRule.MatchString(context.Document.Text)) {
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
	switch class := modalRootClass(modalPath[0]); {
	case class == "micromodal" && microModalDialog(modalPath):
		return "This appears to be a closed MicroModal dialog. Check that its controls stay out of the tab order until the dialog opens."
	case class == "modal" && bootstrapModalDialog(modalPath):
		return "This appears to be a closed Bootstrap dialog. Check that its controls stay out of the tab order until the dialog opens."
	}
	return ""
}

// A dismiss control shows that Bootstrap, not other code, closes and therefore opens this dialog.
func bootstrapModalDialog(path []*template.MarkupElement) bool {
	return hasClassToken(path[1], "modal-dialog") && !hasOpenStateClass(path[1]) &&
		slices.ContainsFunc(path[2:], func(element *template.MarkupElement) bool { return hasClassToken(element, "modal-content") }) &&
		slices.ContainsFunc(template.WalkElements(path[1].Children), func(element *template.MarkupElement) bool {
			return template.IsStaticValue(element, "data-dismiss", "modal") || template.IsStaticValue(element, "data-bs-dismiss", "modal")
		})
}

func microModalDialog(modalPath []*template.MarkupElement) bool {
	overlay, dialog := modalPath[1], modalPath[2]
	overlayClass, _ := template.StaticAttributeText(overlay, "class")
	if overlayClass != "modal__overlay" || !template.IsStaticValue(overlay, "tabindex", "-1") ||
		template.ExplicitRole(dialog) != "dialog" || !template.IsStaticValue(dialog, "aria-modal", "true") {
		return false
	}
	return len(dialog.Children) != 0 && dialog.Children[0].TagName == "header" &&
		someElement(dialog.Children[0].Children, func(child *template.MarkupElement) bool {
			return child.TagName == "button" && template.HasAttribute(child, "data-micromodal-close")
		})
}
