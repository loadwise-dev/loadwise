// Port of lib/accessibility/table-headers.ts.
package corerules

import (
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/template"
)

var tableSections = map[string]bool{"thead": true, "tbody": true, "tfoot": true}
var nativeControls = map[string]bool{"button": true, "input": true, "select": true, "textarea": true}
var namedWhitespace = jsre.MustCompile(`&(?:nbsp;?|(?:NewLine|Tab|NonBreakingSpace|ensp|emsp|emsp13|emsp14|numsp|puncsp|thinsp|ThinSpace|hairsp|VeryThinSpace|MediumSpace|ThickSpace);)`, "g")
var numericReference = jsre.MustCompile(`&#(?:[xX]([0-9a-fA-F]+)|([0-9]+));?`, "g")

const (
	minimumDataTableRows    = 2
	minimumDataTableColumns = 2
	maximumCodePoint        = 0x10ffff
)

func uncertainTableMarkup(element *template.MarkupElement) bool {
	if !element.IsIntrinsic || element.HasSpreadAttributes || element.IsConditional || template.HasAttribute(element, "style") {
		return true
	}
	switch element.TagName {
	case "iframe", "slot", "template":
		return true
	}
	return false
}

// hasNonblankName takes the empty string for an undefined text: both are falsy in the TypeScript.
func hasNonblankName(text string) bool {
	if text == "" {
		return false
	}
	// The markup reader preserves source text. Only references that decode to whitespace affect this check.
	normalized := namedWhitespace.Replace(text, func(match *jsre.Match) string { return " " })
	normalized = numericReference.Replace(normalized, func(match *jsre.Match) string {
		hex, hasHex := match.Group(1)
		decimal, _ := match.Group(2)
		digits, radix := decimal, 10
		if hasHex {
			digits, radix = hex, 16
		}
		codePoint, parsed := jskit.ParseInt(digits, radix)
		if parsed && codePoint <= maximumCodePoint && jskit.Trim(string(rune(codePoint))) == "" {
			return " "
		}
		return match.Groups[0]
	})
	return jskit.Trim(normalized) != ""
}

func cellHasControl(cell *template.MarkupElement) bool {
	for _, element := range template.WalkElements(cell.Children) {
		if nativeControls[element.TagName] {
			return true
		}
	}
	return false
}

func anyAttribute(element *template.MarkupElement, names ...string) bool {
	for _, name := range names {
		if template.HasAttribute(element, name) {
			return true
		}
	}
	return false
}

func dataTableMissingHeaders(table *template.MarkupElement, context *RuleContext) []*rule.Finding {
	document, ancestors := context.Document, context.Ancestors
	if table.TagName != "table" || !context.IsStaticHtml || context.IncludesOtherTemplates {
		return nil
	}
	if anyAttribute(table, "role", "aria-labelledby", "aria-describedby") ||
		someElement(ancestors, func(ancestor *template.MarkupElement) bool {
			return ancestor.TagName == "table" || uncertainTableMarkup(ancestor) || template.IsPossiblyHidden(ancestor)
		}) {
		return nil
	}
	for _, element := range template.WalkElements([]*template.MarkupElement{table}) {
		if uncertainTableMarkup(element) ||
			template.IsPossiblyHidden(element) ||
			(element != table && element.TagName == "table") {
			return nil
		}
	}

	var captions []*template.MarkupElement
	for _, child := range table.Children {
		if child.TagName == "caption" {
			captions = append(captions, child)
		}
	}
	ariaLabel, _ := template.StaticAttributeText(table, "aria-label")
	captionText := ""
	if len(captions) > 0 && captions[0].StaticText != nil {
		captionText = *captions[0].StaticText
	}
	if len(captions) > 1 || (!hasNonblankName(ariaLabel) && !hasNonblankName(captionText)) {
		return nil
	}
	var rows []*template.MarkupElement
	for _, child := range table.Children {
		if child.TagName == "caption" || child.TagName == "colgroup" {
			continue
		}
		if tableSections[child.TagName] {
			rows = append(rows, child.Children...)
		} else {
			rows = append(rows, child)
		}
	}
	width := 0
	if len(rows) > 0 {
		width = len(rows[0].Children)
	}
	if len(rows) < minimumDataTableRows || width < minimumDataTableColumns {
		return nil
	}
	for _, row := range rows {
		if row.TagName != "tr" || len(row.Children) != width {
			return nil
		}
		for _, cell := range row.Children {
			if cell.TagName != "td" || anyAttribute(cell, "headers", "colspan", "rowspan", "role") {
				return nil
			}
		}
	}
	// An interactive control in every cell may be a keypad or form layout.
	everyCellHasControl := true
	for _, row := range rows {
		for _, cell := range row.Children {
			if !cellHasControl(cell) {
				everyCellHasControl = false
			}
		}
	}
	if everyCellHasControl {
		return nil
	}
	return []*rule.Finding{
		finding(
			document,
			table.Line,
			table.Column,
			"a11y-data-table-missing-headers",
			"This named data table has no header cells. Review which cells describe rows or columns and associate them with the data.",
		),
	}
}
