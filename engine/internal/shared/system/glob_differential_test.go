package system

import (
	"math/rand/v2"
	"strings"
	"testing"
	"unicode/utf16"
)

// testEncodedUnits is the earlier matching: convert the whole text to code units, then read them.
func testEncodedUnits(pattern *GlobPattern, text string) bool {
	current := pattern.initial
	units := utf16.Encode([]rune(text))
	for index := 0; index < len(units) && len(current.states) > 0; index++ {
		current = pattern.transition(current, units[index])
	}
	return current.accepting
}

func randomText(random *rand.Rand, pieces []string) string {
	var text strings.Builder
	for range random.IntN(10) {
		text.WriteString(pieces[random.IntN(len(pieces))])
	}
	return text.String()
}

func TestGlobMatchingReadsTextAsItsCodeUnits(t *testing.T) {
	names := []string{"a", "A", "b", "src", "/", ".", "..", "-", " ", "é", "É", "日", "😀", "\u2028", "\n", "\ufffd", "\xff", "\xed\xa0\x80", "\xc3"}
	patterns := append([]string{"*", "**", "**/", "?", "??", "{", "}", ",", "[a-z]", "[!a]", "[é😀]"}, names...)
	random := rand.New(rand.NewPCG(1, 2))
	matched := 0
	for range 4000 {
		source := randomText(random, patterns)
		options := GlobOptions{CharacterClasses: random.IntN(2) == 0}
		earlier, current := GlobExpression(source, options), GlobExpression(source, options)
		for range 40 {
			text := randomText(random, names)
			// Half the names start like the pattern, so matches are common.
			if random.IntN(2) == 0 {
				text = strings.NewReplacer("**", "a/b", "*", "é", "?", "😀", "{", "", "}", "").Replace(source)
			}
			want := testEncodedUnits(earlier, text)
			if got := current.Test(text); got != want {
				t.Fatalf("GlobExpression(%q, %+v).Test(%q) = %v, want %v", source, options, text, got, want)
			}
			if want {
				matched++
			}
		}
	}
	if matched < 1000 {
		t.Fatalf("only %d matches: the random pairs barely exercise matching", matched)
	}
}
