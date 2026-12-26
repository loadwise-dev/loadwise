package corerules

import "github.com/loadwise-dev/loadwise/engine/internal/shared/template"

type emailLayoutKey struct{}

func emailModule(element *template.MarkupElement) bool {
	if element.TagName != "table" || !template.IsStaticValue(element, "role", "module") {
		return false
	}
	// The hidden preview row has no module identifier.
	if template.IsStaticValue(element, "data-type", "preheader") {
		return template.IsStaticValue(element, "class", "module preheader preheader-hide")
	}
	return template.HasAttribute(element, "data-muid") && template.HasAttribute(element, "data-type")
}

func emailModuleCell(ancestors []*template.MarkupElement) bool {
	if len(ancestors) < 3 || ancestors[len(ancestors)-1].TagName != "tr" {
		return false
	}
	table := len(ancestors) - 2
	if ancestors[table].TagName == "tbody" {
		table--
	}
	return table > 0 && emailModule(ancestors[table]) && template.IsStaticValue(ancestors[table-1], "role", "modules-container")
}

// The builder writes its own role vocabulary onto the table layout. Only
// those warnings should point authors to the original template.
func exportedEmailRole(element *template.MarkupElement, context *RuleContext, role string) bool {
	ancestors := context.Ancestors
	switch role {
	case "content-container":
		if element.TagName != "table" || !template.IsStaticValue(element, "class", "outer") {
			return false
		}
	case "modules-container":
		if element.TagName != "td" || !someElement(element.Children, emailModule) {
			return false
		}
	case "module-content":
		if element.TagName != "td" || !emailModuleCell(ancestors) {
			return false
		}
	case "module":
		if !emailModule(element) || len(ancestors) == 0 || !template.IsStaticValue(ancestors[len(ancestors)-1], "role", "modules-container") {
			return false
		}
	default:
		return false
	}
	return someElement(ancestors, func(parent *template.MarkupElement) bool {
		return parent.TagName == "center" && template.IsStaticValue(parent, "class", "wrapper") &&
			template.HasAttribute(parent, "data-link-color") && template.HasAttribute(parent, "data-body-style")
	}) && context.Document.Memo(emailLayoutKey{}, func() any {
		return someElement(template.WalkElements(context.Document.Roots), func(table *template.MarkupElement) bool {
			return emailModule(table) && template.HasAttribute(table, "data-muid") && template.HasAttribute(table, "data-mc-module-version")
		})
	}).(bool)
}
