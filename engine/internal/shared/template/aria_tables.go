// The WAI-ARIA names the invalid-aria rule accepts: ARIA 1.2 plus the 1.3 additions browsers already support.
package template

import (
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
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
	"sectionfooter",
	"sectionheader",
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

// ARIA names are ASCII. Only the input can need more than one UTF-16 unit per character.
// Keep the preceding diagonal value while updating a single row in place.
func editDistance(input []uint16, candidate string, distances []int) int {
	for index := range distances {
		distances[index] = index
	}
	for row := 0; row < len(candidate); row++ {
		diagonal := distances[0]
		distances[0] = row + 1
		for column, unit := range input {
			substitutionCost := 1
			if unit == uint16(candidate[row]) {
				substitutionCost = 0
			}
			above := distances[column+1]
			distances[column+1] = min(above+1, distances[column]+1, diagonal+substitutionCost)
			diagonal = above
		}
	}
	return distances[len(input)]
}

// closestName is the one valid name closest to the misspelling; a tie at the best distance has no clear answer.
func closestName(candidates []string, misspelled string, maximumDistance int) (string, bool) {
	best := ""
	found := false
	bestDistance := maximumDistance + 1
	isTied := false
	misspelledLength := jskit.Length(misspelled)
	var input []uint16
	var distances []int
	for _, candidate := range candidates {
		if abs(len(candidate)-misspelledLength) > maximumDistance {
			continue
		}
		// Allocate only after the length check, so oversized input needs no scratch space.
		if distances == nil {
			input = utf16.Encode([]rune(misspelled))
			distances = make([]int, len(input)+1)
		}
		distance := editDistance(input, candidate, distances)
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
