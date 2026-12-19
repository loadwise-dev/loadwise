// Port of lib/accessibility/aria-tables.ts.
// The WAI-ARIA names the invalid-aria rule accepts: ARIA 1.2 plus the 1.3 additions browsers already support.
package template

import (
	"unicode/utf16"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
)

var ariaAttributeNames = []string{
	"aria-activedescendant",
	"aria-atomic",
	"aria-autocomplete",
	"aria-braillelabel",
	"aria-brailleroledescription",
	"aria-busy",
	"aria-checked",
	"aria-colcount",
	"aria-colindex",
	"aria-colindextext",
	"aria-colspan",
	"aria-controls",
	"aria-current",
	"aria-describedby",
	"aria-description",
	"aria-details",
	"aria-disabled",
	"aria-dropeffect",
	"aria-errormessage",
	"aria-expanded",
	"aria-flowto",
	"aria-grabbed",
	"aria-haspopup",
	"aria-hidden",
	"aria-invalid",
	"aria-keyshortcuts",
	"aria-label",
	"aria-labelledby",
	"aria-level",
	"aria-live",
	"aria-modal",
	"aria-multiline",
	"aria-multiselectable",
	"aria-orientation",
	"aria-owns",
	"aria-placeholder",
	"aria-posinset",
	"aria-pressed",
	"aria-readonly",
	"aria-relevant",
	"aria-required",
	"aria-roledescription",
	"aria-rowcount",
	"aria-rowindex",
	"aria-rowindextext",
	"aria-rowspan",
	"aria-selected",
	"aria-setsize",
	"aria-sort",
	"aria-valuemax",
	"aria-valuemin",
	"aria-valuenow",
	"aria-valuetext",
}

var ariaRoleNames = []string{
	"alert",
	"alertdialog",
	"application",
	"article",
	"banner",
	"blockquote",
	"button",
	"caption",
	"cell",
	"checkbox",
	"code",
	"columnheader",
	"combobox",
	"comment",
	"complementary",
	"contentinfo",
	"definition",
	"deletion",
	"dialog",
	"directory",
	"document",
	"emphasis",
	"feed",
	"figure",
	"form",
	"generic",
	"grid",
	"gridcell",
	"group",
	"heading",
	"image",
	"img",
	"insertion",
	"link",
	"list",
	"listbox",
	"listitem",
	"log",
	"main",
	"mark",
	"marquee",
	"math",
	"menu",
	"menubar",
	"menuitem",
	"menuitemcheckbox",
	"menuitemradio",
	"meter",
	"navigation",
	"none",
	"note",
	"option",
	"paragraph",
	"presentation",
	"progressbar",
	"radio",
	"radiogroup",
	"region",
	"row",
	"rowgroup",
	"rowheader",
	"scrollbar",
	"search",
	"searchbox",
	"separator",
	"slider",
	"spinbutton",
	"status",
	"strong",
	"subscript",
	"suggestion",
	"superscript",
	"switch",
	"tab",
	"table",
	"tablist",
	"tabpanel",
	"term",
	"textbox",
	"time",
	"timer",
	"toolbar",
	"tooltip",
	"tree",
	"treegrid",
	"treeitem",
	// Digital Publishing (DPUB-ARIA) roles.
	"doc-abstract",
	"doc-acknowledgments",
	"doc-afterword",
	"doc-appendix",
	"doc-backlink",
	"doc-biblioentry",
	"doc-bibliography",
	"doc-biblioref",
	"doc-chapter",
	"doc-colophon",
	"doc-conclusion",
	"doc-cover",
	"doc-credit",
	"doc-credits",
	"doc-dedication",
	"doc-endnote",
	"doc-endnotes",
	"doc-epigraph",
	"doc-epilogue",
	"doc-errata",
	"doc-example",
	"doc-footnote",
	"doc-foreword",
	"doc-glossary",
	"doc-glossref",
	"doc-index",
	"doc-introduction",
	"doc-noteref",
	"doc-notice",
	"doc-pagebreak",
	"doc-pagefooter",
	"doc-pageheader",
	"doc-pagelist",
	"doc-part",
	"doc-preface",
	"doc-prologue",
	"doc-pullquote",
	"doc-qna",
	"doc-subtitle",
	"doc-tip",
	"doc-toc",
	// Graphics-ARIA roles.
	"graphics-document",
	"graphics-object",
	"graphics-symbol",
}

const maxSuggestionDistance = 2

// Two edits turn most short words into some other short role (`text` into `term`), so short values allow only one.
const shortRoleLength = 6
const shortRoleSuggestionDistance = 1

// HTML element names typed as roles, mapped to the landmark role the element itself has.
var elementNameRoles = map[string]string{
	"nav":    "navigation",
	"header": "banner",
	"footer": "contentinfo",
	"aside":  "complementary",
}

// ValidAttributeNames is validAttributeNames.
var ValidAttributeNames = jskit.NewSet(ariaAttributeNames...)

// ValidRoleNames is validRoleNames.
var ValidRoleNames = jskit.NewSet(ariaRoleNames...)

// editDistance counts UTF-16 units like the TypeScript, which indexes the strings.
func editDistance(first string, second string) int {
	firstUnits := utf16Units(first)
	secondUnits := utf16Units(second)
	previousRow := make([]int, len(secondUnits)+1)
	for index := range previousRow {
		previousRow[index] = index
	}
	for row := 1; row <= len(firstUnits); row++ {
		currentRow := []int{row}
		for column := 1; column <= len(secondUnits); column++ {
			substitutionCost := 1
			if firstUnits[row-1] == secondUnits[column-1] {
				substitutionCost = 0
			}
			currentRow = append(currentRow, min(previousRow[column]+1, currentRow[column-1]+1, previousRow[column-1]+substitutionCost))
		}
		previousRow = currentRow
	}
	return previousRow[len(secondUnits)]
}

// closestName is the one valid name closest to the misspelling; a tie at the best distance has no clear answer.
func closestName(candidates []string, misspelled string, maximumDistance int) (string, bool) {
	best := ""
	found := false
	bestDistance := maximumDistance + 1
	isTied := false
	misspelledLength := jskit.Length(misspelled)
	for _, candidate := range candidates {
		if abs(jskit.Length(candidate)-misspelledLength) > maximumDistance {
			continue
		}
		distance := editDistance(misspelled, candidate)
		if distance > maximumDistance {
			continue
		}
		if distance < bestDistance {
			best = candidate
			found = true
			bestDistance = distance
			isTied = false
		} else if distance == bestDistance {
			isTied = true
		}
	}
	if isTied {
		return "", false
	}
	return best, found
}

func utf16Units(text string) []uint16 {
	return utf16.Encode([]rune(text))
}

func abs(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

// ClosestAttributeName is closestAttributeName; the second result is false where the TS returns undefined.
func ClosestAttributeName(misspelled string) (string, bool) {
	if ValidAttributeNames.Has(misspelled) {
		return misspelled, true
	}
	return closestName(ariaAttributeNames, misspelled, maxSuggestionDistance)
}

// closestRoleName is closestRoleName with its default maximumDistance.
func closestRoleName(misspelled string, maximumDistance int) (string, bool) {
	distance := maximumDistance
	if jskit.Length(misspelled) < shortRoleLength {
		distance = min(maximumDistance, shortRoleSuggestionDistance)
	}
	return closestName(ariaRoleNames, misspelled, distance)
}

// SuggestedRoleName is suggestedRoleName: the role to suggest for an invalid role value, the role of an element name
// typed as a role, else the closest role. The second result is false where the TS returns undefined.
func SuggestedRoleName(invalidRole string) (string, bool) {
	if role, ok := elementNameRoles[invalidRole]; ok {
		return role, true
	}
	return closestRoleName(invalidRole, maxSuggestionDistance)
}
