// Port of lib/shared/system/nearest-match.ts.
package system

import (
	"fmt"
	"unicode/utf16"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
)

// Suggests the known name a mistyped command, flag, rule id or config key most likely meant.
const maxSuggestionDistance = 3

// A short name allows fewer edits, so `a` never suggests `sec`.
const charactersPerAllowedEdit = 3

// codeUnits is the string as JavaScript indexes it: UTF-16 code units.
func codeUnits(text string) []uint16 {
	return utf16.Encode([]rune(text))
}

// editDistance: a swapped pair of neighbouring letters ("chekc") counts as one edit: it is the most common typo, and
// counting it as two would rule out a suggestion for a short name.
func editDistance(firstText string, secondText string) int {
	first, second := codeUnits(firstText), codeUnits(secondText)
	var beforePrevious []int
	previous := make([]int, len(second)+1)
	for index := range previous {
		previous[index] = index
	}
	for row := 1; row <= len(first); row++ {
		current := []int{row}
		for column := 1; column <= len(second); column++ {
			substitution := previous[column-1]
			if first[row-1] != second[column-1] {
				substitution++
			}
			isNeighbourSwap := row > 1 && column > 1 && first[row-1] == second[column-2] && first[row-2] == second[column-1]
			best := min(previous[column]+1, current[column-1]+1, substitution)
			if isNeighbourSwap {
				best = min(best, beforePrevious[column-2]+1)
			}
			current = append(current, best)
		}
		beforePrevious = previous
		previous = current
	}
	return previous[len(second)]
}

// NearestMatch returns the closest candidate within a few edits, or ok false (`undefined`) when nothing is close
// enough to suggest. Ties keep the first candidate, so the result follows the caller's order.
func NearestMatch(input string, candidates []string) (string, bool) {
	typed := jskit.ToLowerCase(input)
	typedLength := jskit.Length(typed)
	allowed := min(maxSuggestionDistance, max(1, typedLength/charactersPerAllowedEdit))
	best, found := "", false
	bestDistance := allowed + 1
	for _, candidate := range candidates {
		normalized := jskit.ToLowerCase(candidate)
		if typed == normalized {
			return candidate, true
		}
		// Every extra character costs at least one edit, and a tie cannot displace the first match.
		difference := typedLength - jskit.Length(normalized)
		if difference < 0 {
			difference = -difference
		}
		if difference >= bestDistance {
			continue
		}
		distance := editDistance(typed, normalized)
		if distance < bestDistance {
			best, found = candidate, true
			bestDistance = distance
		}
	}
	return best, found
}

// DidYouMean is the sentence to append to an "unknown name" message, or an empty string without a close match.
func DidYouMean(input string, candidates []string) string {
	suggestion, found := NearestMatch(input, candidates)
	if !found {
		return ""
	}
	return fmt.Sprintf(" Did you mean \"%s\"?", suggestion)
}
