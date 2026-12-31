package coreautofocus

import (
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// Headless UI's Menu.Item renders no element of its own: its only child takes the item's role, and Enter or Space on
// the open menu clicks it. Listbox and Combobox options select a value instead, so their children are not clicked.

// The tag's own name must be the one imported: another library's Menu can sit beside Headless UI's under an alias.
var headlessImports = map[string]*regexp.Regexp{"Menu.Item": headlessImport("Menu"), "MenuItem": headlessImport("MenuItem")}

func headlessImport(name string) *regexp.Regexp {
	return regexp.MustCompile(`import\s*\{(?:[^{}]*,)?\s*` + name + `\s*(?:,[^{}]*)?\}\s*from\s*['"]@headlessui/`)
}

func isMenuItemBody(element *template.MarkupElement, context *RuleContext) bool {
	if len(context.Ancestors) == 0 {
		return false
	}
	item := context.Ancestors[len(context.Ancestors)-1]
	imported := headlessImports[item.TagName]
	return imported != nil && len(item.Children) == 1 &&
		!template.HasAttribute(item, "as") && !item.HasSpreadAttributes && imported.MatchString(context.Document.Text)
}
