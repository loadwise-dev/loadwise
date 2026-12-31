package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const pageHiddenPickerReason = "A stylesheet this page loads hides this file picker and a script of the page opens it, so nobody meets the input itself. Check that the visible trigger has an accessible name."

var scriptShowsElement = regexp.MustCompile(`(?:^|[^\w$.])([A-Za-z_$][\w$]*)[?!]*\.(?:style\s*(?:=[^=]|\.(?:display|visibility|cssText|setProperty)|\[)|classList\b|className\s*=[^=]|hidden\s*=[^=]|(?:addClass|removeClass|toggleClass|setStyle|css|show)\(|(?:set|remove)Attribute\(\s*['"](?:style|class|hidden))`)

// hiddenPageFilePicker is true for a plain HTML file input with an id when a stylesheet the page loads hides it at every
// width, no rule that may match it shows it, and a script of the page opens it without showing it.
func hiddenPageFilePicker(element *template.MarkupElement, context *RuleContext) bool {
	if !plainHtmlFile.Test(context.Document.File) || !isPlainFilePicker(element) {
		return false
	}
	id, hasID := template.StaticAttributeText(element, "id")
	if !hasID || id == "" {
		return false
	}
	names := staticSelectorNames(element)
	if !pageRuleHides(context.Ancestors, element, names, linkedStyleDeclarations(context)) {
		return false
	}
	scripts := pageScriptSources(context)
	if len(scripts) == 0 {
		return false
	}
	cleaned := make([]string, 0, len(scripts))
	for _, script := range scripts {
		cleaned = append(cleaned, withoutComments(script))
	}
	return opensHiddenFilePicker(id, strings.Join(cleaned, "\n"))
}

// pageRuleHides is plainRuleHides for standalone HTML pages, skipping descendant wildcard rules like `.panel *`
// whose required ancestor class is absent from the element's ancestors.
func pageRuleHides(ancestors []*template.MarkupElement, element *template.MarkupElement, names []string, declarations []styleDeclaration) bool {
	hidden := false
	for _, declaration := range declarations {
		shows := shownDeclaration.MatchString(declaration.text)
		for _, selector := range declaration.selectors {
			if shows && mayMatch(selector, element, names) && !excludedByAncestorClass(selector, ancestors) {
				return false
			}
			if !declaration.conditional && goneDeclaration.MatchString(declaration.text) && isPlainSelector(selector, element, names) {
				hidden = true
			}
		}
	}
	return hidden
}

// excludedByAncestorClass is true for a descendant wildcard selector (such as `.footer *`) whose outer compound is
// a single static class or id that no ancestor in the document carries.
func excludedByAncestorClass(selector string, ancestors []*template.MarkupElement) bool {
	parts := strings.Fields(selector)
	if len(parts) != 2 || parts[1] != "*" {
		return false
	}
	outer := parts[0]
	if classOrID.FindString(outer) != outer {
		return false
	}
	for _, ancestor := range ancestors {
		if isPlainSelector(outer, ancestor, staticSelectorNames(ancestor)) {
			return false
		}
	}
	return true
}

func linkedStyleDeclarations(context *RuleContext) []styleDeclaration {
	var declarations []styleDeclaration
	for _, block := range styleBlock.FindAllStringSubmatch(context.Document.Text, -1) {
		if media := mediaAttribute.FindStringSubmatch(block[1]); media == nil || appliesOnScreen(media[1]) {
			declarations = appendDeclarations(declarations, block[2])
		}
	}
	for _, source := range linkedStylesheets(context) {
		declarations = appendDeclarations(declarations, source)
	}
	return declarations
}

var pickerClick = regexp.MustCompile(`([\w$]+)[?!]?\.click\(`)

// opensHiddenFilePicker checks that the script clicks the element with this id (directly or through a variable holding
// getElementById(id)) and never writes style or class changes to that element.
func opensHiddenFilePicker(id, source string) bool {
	if !strings.Contains(source, ".click(") {
		return false
	}
	quoted := regexp.QuoteMeta(id)
	aliases := elementAliases(quoted, source)
	aliasSet := make(map[string]bool, len(aliases))
	for _, alias := range aliases {
		aliasSet[alias] = true
	}
	clicked := regexp.MustCompile(`getElementById\(\s*['"]` + quoted + `['"]\s*\)[^;\n]{0,40}\.click\(`).MatchString(source)
	if !clicked && len(aliasSet) > 0 {
		for _, match := range pickerClick.FindAllStringSubmatch(source, -1) {
			if aliasSet[match[1]] {
				clicked = true
				break
			}
		}
	}
	if !clicked {
		return false
	}
	directShow := regexp.MustCompile(`getElementById\(\s*['"]` + quoted + `['"]\s*\)[^;\n]{0,40}\.(?:style|classList|className|hidden\s*=|(?:addClass|removeClass|toggleClass|setStyle|css|show)\(|(?:set|remove)Attribute\b)`)
	if directShow.MatchString(source) {
		return false
	}
	for _, match := range scriptShowsElement.FindAllStringSubmatch(source, -1) {
		if aliasSet[match[1]] {
			return false
		}
	}
	return true
}

func elementAliases(quotedID, source string) []string {
	pattern := regexp.MustCompile(`(?:const|let|var)\s+([A-Za-z_$][\w$]*)\s*=\s*document\.getElementById\(\s*['"]` + quotedID + `['"]\s*\)`)
	var aliases []string
	for _, match := range pattern.FindAllStringSubmatch(source, -1) {
		aliases = append(aliases, match[1])
	}
	return aliases
}
