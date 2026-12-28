package corerules

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// lacksTranslateDirective: angular-translate reads `translate-attr-title` only on an element that also has its
// `translate` directive. The object form `translate-attr` is a directive of its own.
func lacksTranslateDirective(element *template.MarkupElement, attribute *template.MarkupAttribute) bool {
	return strings.HasPrefix(strings.TrimPrefix(attribute.Name, "data-"), "translate-attr-") &&
		!template.HasAttribute(element, "translate") && !template.HasAttribute(element, "data-translate")
}
