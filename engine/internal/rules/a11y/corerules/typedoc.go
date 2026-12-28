package corerules

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

type typeDocKey struct{}
type typeDocPositions map[template.LineColumn]bool

func typeDocThemeFinding(document *template.MarkupDocument, finding *rule.Finding) bool {
	if !document.StandaloneHtml || (finding.RuleID() != "a11y-heading-level-skipped" && finding.RuleID() != "a11y-missing-form-label") {
		return false
	}
	positions := document.Memo(typeDocKey{}, func() any { return typeDocThemePositions(document) }).(typeDocPositions)
	return positions[template.LineColumn{Line: finding.Line(), Column: finding.Column()}]
}

func typeDocAttr(element *template.MarkupElement, name string) string {
	value, _ := template.StaticAttributeText(element, name)
	return value
}

// The theme can omit its generator credit. Check the actual script elements and the toolbar instead.
func typeDocThemePositions(document *template.MarkupDocument) typeDocPositions {
	if !strings.Contains(document.Text, "tsd-nav-script") || !plainHtmlFile.Test(document.File) ||
		len(document.Roots) != 1 || editablePageSource(document.Text) {
		return nil
	}
	root := document.Roots[0]
	if root.TagName != "html" || len(root.Children) != 2 || root.Children[0].TagName != "head" || root.Children[1].TagName != "body" {
		return nil
	}
	base := typeDocAttr(root, "data-base")
	if base == "" {
		return nil
	}
	base = strings.TrimPrefix(base, "./")
	var search, navigation bool
	for _, element := range root.Children[0].Children {
		if element.TagName != "script" {
			continue
		}
		source := strings.TrimPrefix(typeDocAttr(element, "src"), "./")
		switch typeDocAttr(element, "id") {
		case "tsd-search-script":
			search = source == base+"assets/search.js"
		case "tsd-nav-script":
			navigation = source == base+"assets/navigation.js"
		}
	}
	if !search || !navigation {
		return nil
	}
	body := root.Children[1]
	for _, child := range body.Children {
		if child.TagName == "header" && typeDocAttr(child, "class") == "tsd-page-toolbar" {
			positions := make(typeDocPositions)
			positions.collect(document, body, false)
			return positions
		}
	}
	return nil
}

// Author-written Markdown can contain its own headings and controls. Restrict the
// theme to its own panels and the search dialog in the top-level toolbar.
func (positions typeDocPositions) collect(document *template.MarkupDocument, parent *template.MarkupElement, toolbar bool) {
	class := typeDocAttr(parent, "class")
	if class == "tsd-comment tsd-typography" {
		for _, tag := range parent.Children {
			if typeDocCommentTag(tag) {
				heading := tag.Children[0]
				positions[template.LineColumn{Line: heading.Line, Column: heading.Column}] = true
			}
		}
		return
	}
	if strings.Contains(class, "tsd-typography") || class == "tsd-comment" {
		return
	}
	for index, child := range parent.Children {
		if typeDocHeading(document, parent, index, class) || (toolbar && typeDocSearch(parent, child)) {
			positions[template.LineColumn{Line: child.Line, Column: child.Column}] = true
		}
		if len(child.Children) != 0 {
			positions.collect(document, child, toolbar || parent.TagName == "body" && typeDocAttr(child, "class") == "tsd-page-toolbar")
		}
	}
}

func typeDocSearch(parent, child *template.MarkupElement) bool {
	return parent.TagName == "dialog" && typeDocAttr(parent, "id") == "tsd-search" &&
		child.TagName == "input" && typeDocAttr(child, "id") == "tsd-search-input" &&
		typeDocAttr(child, "role") == "combobox" && typeDocAttr(child, "aria-controls") == "tsd-search-results"
}

func typeDocHeading(document *template.MarkupDocument, parent *template.MarkupElement, index int, class string) bool {
	heading := parent.Children[index]
	if !strings.HasPrefix(class, "tsd-") || (heading.TagName != "h3" && heading.TagName != "h4" && heading.TagName != "h5") {
		return false
	}
	source := template.TextFrom(document, heading.Line, heading.Column)
	if parent.TagName == "summary" {
		return class == "tsd-accordion-summary" && strings.HasPrefix(source, "<h3>Settings</h3>") ||
			class == "tsd-accordion-summary tsd-index-summary" && strings.HasPrefix(source, `<h5 class="tsd-index-heading uppercase">Index</h5>`)
	}
	if class == "tsd-description" {
		return strings.HasPrefix(source, `<h4 class="tsd-returns-title">Returns `) && len(heading.Children) > 0 &&
			strings.HasPrefix(typeDocAttr(heading.Children[0], "class"), "tsd-signature-")
	}
	if index != 0 || len(parent.Children) < 2 || parent.Children[1].TagName != "ul" {
		return false
	}
	return typeDocPanelHeading(class, typeDocAttr(parent.Children[1], "class"), source)
}

func typeDocPanelHeading(panel, list, source string) bool {
	switch panel {
	case "tsd-panel tsd-hierarchy":
		return list == "tsd-hierarchy" && (strings.HasPrefix(source, "<h4>Hierarchy</h4>") ||
			strings.HasPrefix(source, `<h4>Hierarchy (<a href="../hierarchy.html#`))
	case "tsd-type-declaration":
		return list == "tsd-parameters" && strings.HasPrefix(source, "<h4>Type Declaration</h4>")
	case "tsd-parameters":
		return list == "tsd-parameter-list" && strings.HasPrefix(source, `<h4 class="tsd-parameters-title">Parameters</h4>`)
	case "tsd-panel":
		return list == "tsd-type-parameter-list" && strings.HasPrefix(source, "<h4>Type Parameters</h4>") ||
			list == "tsd-signatures" && strings.HasPrefix(source, `<h4 class="tsd-before-signature">Indexable</h4>`)
	}
	return false
}

func typeDocCommentTag(tag *template.MarkupElement) bool {
	if len(tag.Children) == 0 || tag.Children[0].TagName != "h4" {
		return false
	}
	heading := tag.Children[0]
	id := typeDocAttr(heading, "id")
	if id == "" || typeDocAttr(tag, "class") != "tsd-tag-"+id || typeDocAttr(heading, "class") != "tsd-anchor-link" || len(heading.Children) != 1 {
		return false
	}
	link := heading.Children[0]
	return link.TagName == "a" && typeDocAttr(link, "class") == "tsd-anchor-icon" && typeDocAttr(link, "href") == "#"+id
}
