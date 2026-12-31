package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// Marks of a template that the server can choose between tags with: Django, Handlebars, PHP, ERB, JSP, FreeMarker,
// Thymeleaf, Blade and Velocity.
var serverTemplate = regexp.MustCompile(`\{\{|\{%|\{#|<%|<\?(?:php|=)|<#|\$\{|<c:|\sth:|(?m:^\s*[@#](?:if|else|elseif|foreach|unless|switch|section)\b)`)

// replacedViewportReason says that a later tag replaces this one, or "".
func replacedViewportReason(element *template.MarkupElement, context *RuleContext) string {
	// The two tags of a template can stand in different branches, of which a page gets one.
	if !replacedByLaterViewport(element, context.Ancestors) || serverTemplate.MatchString(context.Document.Text) {
		return ""
	}
	return "A later viewport tag in the same head replaces this one. Remove this tag, and check the zoom settings of the other."
}

func replacedByLaterViewport(element *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	// `Head` is the component that framework pages use for it.
	if len(ancestors) == 0 || !strings.EqualFold(ancestors[len(ancestors)-1].TagName, "head") {
		return false
	}
	siblings := ancestors[len(ancestors)-1].Children
	later := siblings[slices.Index(siblings, element)+1:]
	return slices.ContainsFunc(later, func(sibling *template.MarkupElement) bool {
		content, written := template.StaticAttributeText(sibling, "content")
		return sibling.TagName == "meta" && !sibling.IsConditional && template.IsStaticValue(sibling, "name", "viewport") &&
			written && len(viewportDirectives(content)) > 0
	})
}
