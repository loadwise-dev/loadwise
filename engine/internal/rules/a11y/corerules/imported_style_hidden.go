package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocus"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const (
	importedStyleHiddenReason = "A stylesheet that this component imports keeps this element off the page and nothing here shows it, so nobody meets it. Check the name of the visible control that stands for it, if there is one."
	hiddenAroundReason        = "An inline `display: none` around this control keeps it off the page and nothing in this file shows it, so screen readers skip it. Check that no other script shows it."
	styleConstantReason       = "The style constant of this element is `display: none` and nothing here shows it, so nobody meets it. Check the name of the visible control that stands for it, if there is one."
)

// A module that imports more stylesheets than this is the entry of an application, not a component with a style of its own.
const maxImportedStylesheets = 4

var stylesheetImport = regexp.MustCompile(`(?m)(?:^|;)[ \t]*import\s*['"]([^'"\n]+\.(?:css|scss|less|sass|styl))['"]`)

type importedStylesKey struct{}

// importedStyleDeclarations are the declarations of every stylesheet that a JSX module imports for its effect. There are
// none when one of them cannot be read, since that one may show what another hides.
func importedStyleDeclarations(context *RuleContext) []styleDeclaration {
	return context.Document.Memo(importedStylesKey{}, func() any {
		imports := stylesheetImport.FindAllStringSubmatch(context.Document.Text, -1)
		// A JSX document is named relative to the scanned folder and keeps its location apart.
		file := context.Document.SourcePath
		if file == "" {
			file = context.Document.File
		}
		if len(imports) == 0 || len(imports) > maxImportedStylesheets || context.FileSystem == nil || !isAbsolutePath(file) {
			return []styleDeclaration(nil)
		}
		directory := tspath.GetDirectoryPath(tspath.NormalizePath(file))
		var declarations []styleDeclaration
		for _, imported := range imports {
			if !strings.HasPrefix(imported[1], ".") || !bracedStylesheet.MatchString(imported[1]) {
				return []styleDeclaration(nil)
			}
			source, err := system.ReadBoundedSource(context.FileSystem, tspath.CombinePaths(directory, imported[1]), "Imported stylesheet")
			if err != nil {
				return []styleDeclaration(nil)
			}
			declarations = appendDeclarations(declarations, source)
		}
		return declarations
	}).([]styleDeclaration)
}

// neverShownByOwnCode explains an element of a JSX component that its imported stylesheet, or a constant of the module,
// takes off the page at every width and in every state.
func neverShownByOwnCode(chain []*template.MarkupElement, context *RuleContext) string {
	element := chain[len(chain)-1]
	if !jsxSource.Test(context.Document.File) || !element.IsIntrinsic || element.HasSpreadAttributes {
		return ""
	}
	reason := ""
	if template.HasAttribute(element, "style") {
		if hiddenByStyleConstant(element, context.Document) {
			reason = styleConstantReason
		}
	} else if worksUnseen(element) && hiddenByImportedStylesheet(chain, context) {
		reason = importedStyleHiddenReason
	}
	if reason == "" || fileShowsElements(context.Document) {
		return ""
	}
	return reason
}

// worksUnseen: a file picker that another control opens, and an empty submit button that lets Enter send a form. An imported
// stylesheet is global, so another one may show any other control again, such as the menu button of small screens.
func worksUnseen(element *template.MarkupElement) bool {
	switch element.TagName {
	case "input":
		return template.IsStaticValue(element, "type", "file")
	case "button":
		return template.IsStaticValue(element, "type", "submit") && len(element.Children) == 0
	}
	return false
}

// hiddenByImportedStylesheet is false as soon as any rule that shows something may mean the element.
func hiddenByImportedStylesheet(chain []*template.MarkupElement, context *RuleContext) bool {
	element := chain[len(chain)-1]
	names := staticSelectorNames(element)
	if len(names) == 0 || bindsClassOrStyle(element) || hasDisplayingClass(element) {
		return false
	}
	hidden := false
	for _, declaration := range importedStyleDeclarations(context) {
		shows, hides := shownDeclaration.MatchString(declaration.text), !declaration.conditional && goneDeclaration.MatchString(declaration.text)
		if !shows && !hides {
			continue
		}
		for _, selector := range declaration.selectors {
			if shows && mayMatch(selector, element, names) {
				return false
			}
			hidden = hidden || hides && selectsInChain(selector, chain, names)
		}
	}
	return hidden
}

// selectsInChain reads `.search .submit`: the last part is the element's own class or id, and each part before it is one
// that an element around it in this markup always has.
func selectsInChain(selector string, chain []*template.MarkupElement, names []string) bool {
	parts := strings.Fields(selector)
	if len(parts) == 0 || !isPlainSelector(parts[len(parts)-1], chain[len(chain)-1], names) {
		return false
	}
	outer := chain[:len(chain)-1]
	for index := len(parts) - 2; index >= 0; index-- {
		holder := lastIndexFunc(outer, func(ancestor *template.MarkupElement) bool {
			return !bindsClassOrStyle(ancestor) && isPlainSelector(parts[index], ancestor, staticSelectorNames(ancestor))
		})
		if holder < 0 {
			return false
		}
		outer = outer[:holder]
	}
	return true
}

func lastIndexFunc(elements []*template.MarkupElement, test func(element *template.MarkupElement) bool) int {
	for index := len(elements) - 1; index >= 0; index-- {
		if test(elements[index]) {
			return index
		}
	}
	return -1
}

var styleName = regexp.MustCompile(`^\{?\s*([A-Za-z_$][\w$]*)\s*\}?$`)

// hiddenByStyleConstant reads `style={HIDDEN}` where the module declares `const HIDDEN = { display: 'none' }`. The
// module may only choose it as a style: code that writes to it, or takes the name for something else, can show the element.
func hiddenByStyleConstant(element *template.MarkupElement, document *template.MarkupDocument) bool {
	style := template.AttributeNamed(element, "style")
	if style.Value.Kind != template.MarkupValueDynamic {
		return false
	}
	named := styleName.FindStringSubmatch(strings.TrimSpace(template.WrittenValue(document, style)))
	if named == nil {
		return false
	}
	name := regexp.QuoteMeta(named[1])
	source := withoutComments(document.Text)
	declared := template.DynamicPattern(`(?m)^(?:export\s+)?const\s+`+name+`(?:\s*:\s*[\w.<>, ]+)?\s*=\s*(\{[^{}]*\})`).FindAllStringSubmatch(source, -1)
	if len(declared) != 1 || !undisplayedStyleObject.MatchString(declared[0][1]) {
		return false
	}
	mentions := template.DynamicPattern(`(?:^|[^\w$])`+name+`(?:[^\w$]|$)`).FindAllString(source, -1)
	uses := template.DynamicPattern(`(?:=\{\s*|[?:]\s*)`+name+`\s*[}:;\n]`).FindAllString(source, -1)
	return len(mentions) == len(uses)+1
}

// The classes of parts that a widget library or another script opens.
var openedLater = regexp.MustCompile(`(?i)modal|dialog|popup|popover|dropdown|menu|collapse|accordion|drawer|overlay|panel|tab|step|toggle|hidden|hide|js-`)

// hiddenAround is true when an inline `display: none` on an element without an id, by which a script would find it, takes
// everything inside off the page. Stylesheets of this file could override it only with priority.
func hiddenAround(context *RuleContext) bool {
	if fileShowsElements(context.Document) {
		return false
	}
	return slices.ContainsFunc(context.Ancestors, func(ancestor *template.MarkupElement) bool {
		class, _ := template.StaticAttributeText(ancestor, "class")
		return !template.HasAttribute(ancestor, "id") && !openedLater.MatchString(class) && !bindsStyle(ancestor) && !hasDirective(ancestor) &&
			template.HasHiddenInlineStyle(ancestor, context.HasStylesheet, template.HiddenStyleDescendants)
	})
}

type fileShowsElementsKey struct{}

// fileShowsElements: a page without scripts and handlers can still hold placeholders such as `{{labels.style}}`, which read
// like script.
func fileShowsElements(document *template.MarkupDocument) bool {
	return document.Memo(fileShowsElementsKey{}, func() any {
		if plainHtmlFile.Test(document.File) && !htmlScript.Test(document.Text) && !coreautofocus.HasInlineEventHandlers(document) {
			return false
		}
		return scriptShows.MatchString(document.Text) || scriptReveals.MatchString(document.Text)
	}).(bool)
}
