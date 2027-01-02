// Shared pieces of the template list-identity rules (svelte-each-missing-key, svelte-index-as-key, vue-index-as-key,
// angular-track-by-index): reading loop headers and recognizing lists whose position is their identity. The rules
// report only rows holding state the DOM keeps per row: form controls, two-way bindings and transitions. Components
// alone do not count, since most rendered in lists are presentational.
package collections

import (
	"strings"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

// Never mutated after initialisation.
var openers = map[uint16]uint16{'(': ')', '[': ']', '{': '}'}
var literalItem = jsre.MustCompile(`^(?:'[^']*'|"[^"]*"|-?\d+(?:\.\d+)?|true|false)$`, "")

// `{ length: n }`, `Array(n)`, `Array.from({ length: n })` or `5`: a range of positions, whose index is the identity.
var rangeOfPositions = jsre.MustCompile(`^(?:\{\s*length\s*:|(?:new\s+)?Array\s*\(|Array\.from\s*\(\s*\{\s*length\s*:|\d+$)`, "")

// Form controls keep what the user typed, checked or focused in the DOM node itself.
var formControls = jskit.NewSet("input", "select", "textarea")

// A literal array or a range of positions: lists whose rows keep their identity whatever the key.
func IsFixedList(expression string) bool {
	list := jskit.Trim(expression)
	if !strings.HasPrefix(list, "[") || !strings.HasSuffix(list, "]") {
		return rangeOfPositions.Test(list)
	}
	// Split once so spacing between elements is never reconsidered by the literal matcher.
	items := SplitTopLevel(list[1:len(list)-1], ",")
	if items == nil {
		return false
	}
	if len(items) > 0 && items[len(items)-1] == "" {
		items = items[:len(items)-1]
	}
	for _, item := range items {
		if !literalItem.Test(item) {
			return false
		}
	}
	return true
}

// `_` or `_row`: a loop variable named as unused, so the row has no item identity to key by but its position.
func IsUnusedAlias(name string) bool {
	return strings.HasPrefix(name, "_")
}

// IsIndexKey accepts only the index identifier surrounded by whitespace and paired parentheses.
func IsIndexKey(expression, index string) bool {
	key := jskit.Trim(expression)
	for strings.HasPrefix(key, "(") && strings.HasSuffix(key, ")") {
		key = jskit.Trim(key[1 : len(key)-1])
	}
	return key == index
}

func IsFormControl(tagName string) bool {
	return formControls.Has(tagName)
}

// The offset just past the bracket closing the one at `open`, skipping string literals; -1 when it never closes or
// the brackets do not pair up. Offsets are UTF-16 units as in JS.
func ClosingBracket(text string, open int) int {
	return closingBracketOfUnits(utf16.Encode([]rune(text)), open)
}

// ClosingBracketBytes is ClosingBracket with byte offsets, without converting the text: every character it looks for is
// ASCII, which no other character holds a byte of.
func ClosingBracketBytes(text string, open int) int {
	return closingBracket(len(text), func(index int) uint16 { return uint16(text[index]) }, open)
}

func closingBracketOfUnits(text []uint16, open int) int {
	return closingBracket(len(text), func(index int) uint16 { return text[index] }, open)
}

func closingBracket(length int, characterAt func(int) uint16, open int) int {
	var expected []uint16
	var quote uint16
	for index := open; index < length; index++ {
		character := characterAt(index)
		if quote != 0 {
			if character == '\\' {
				index++
			} else if character == quote {
				quote = 0
			}
		} else if character == '"' || character == '\'' || character == '`' {
			quote = character
		} else if closer, isOpener := openers[character]; isOpener {
			expected = append(expected, closer)
		} else if character == ')' || character == ']' || character == '}' {
			// `expected.pop() !== character`: an empty stack pops undefined, which never matches.
			if len(expected) == 0 || expected[len(expected)-1] != character {
				return -1
			}
			expected = expected[:len(expected)-1]
			if len(expected) == 0 {
				return index + 1
			}
		}
	}
	return -1
}

// The parts of `text` between top-level commas, outside brackets and string literals; nil (TS undefined) when
// unbalanced. The TS default separator is ",".
func SplitTopLevel(text string, separator string) []string {
	units := utf16.Encode([]rune(text))
	separatorUnits := utf16.Encode([]rune(separator))
	parts := []string{}
	start := 0
	index := 0
	for index < len(units) {
		character := units[index]
		_, isOpener := openers[character]
		if isOpener || character == '"' || character == '\'' || character == '`' {
			var end int
			if isOpener {
				end = closingBracketOfUnits(units, index)
			} else {
				end = closingQuoteOfUnits(units, index)
			}
			if end == -1 {
				return nil
			}
			index = end
			continue
		}
		if len(separatorUnits) == 1 && character == separatorUnits[0] {
			parts = append(parts, jskit.Trim(string(utf16.Decode(units[start:index]))))
			start = index + 1
		}
		index++
	}
	parts = append(parts, jskit.Trim(string(utf16.Decode(units[start:]))))
	return parts
}

func closingQuoteOfUnits(text []uint16, open int) int {
	for index := open + 1; index < len(text); index++ {
		if text[index] == '\\' {
			index++
		} else if text[index] == text[open] {
			return index + 1
		}
	}
	return -1
}
