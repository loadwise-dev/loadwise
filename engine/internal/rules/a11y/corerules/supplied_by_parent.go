package corerules

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// Props that take an element as a template: the component renders it with its own props merged in.
var elementTemplateProps = []string{"render", "as", "component"}

// Attributes that name an image or a frame.
var namingAttributes = []string{"alt", "aria-label", "aria-labelledby", "title"}

// suppliedByParentReason: the element is the template of a component that gets the missing attribute itself, or
// receives its caller's props, and passes them on to the element.
func suppliedByParentReason(element *template.MarkupElement, context *RuleContext) string {
	if len(context.Ancestors) == 0 {
		return ""
	}
	parent := context.Ancestors[len(context.Ancestors)-1]
	if parent.IsIntrinsic || !isElementTemplate(element, parent, context.Document) {
		return ""
	}
	if parent.HasSpreadAttributes || slices.ContainsFunc(namingAttributes, func(name string) bool {
		return template.HasAttribute(parent, name)
	}) {
		return "The surrounding component renders this element with its own props, which can supply the missing attribute. Check the callers."
	}
	return ""
}

func isElementTemplate(element, parent *template.MarkupElement, document *template.MarkupDocument) bool {
	start := template.TextFrom(document, element.Line, element.Column)
	for _, attribute := range parent.Attributes {
		if !slices.Contains(elementTemplateProps, attribute.Name) {
			continue
		}
		value := template.WrittenValue(document, attribute)
		written := template.TextFrom(document, attribute.Line, attribute.Column)
		// Both texts run to the end of the document, so their lengths give the distance between them.
		distance := len(written) - len(start)
		if value != "" && distance > 0 && distance <= strings.Index(written, value)+len(value) {
			return true
		}
	}
	return false
}
