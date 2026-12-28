package jskit

import (
	"strings"
	"sync"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

// collators pools root-locale collators: a collate.Collator keeps scratch buffers and is not safe for concurrent use.
var collators = sync.Pool{New: func() any { return collate.New(language.Und) }}

// replacementCharacter is U+FFFD. ICU's root collation sorts it after every letter, symbol and ideograph; Go's
// collation tables sort it among the symbols. It is stood in for by U+10FFFD, which Go sorts after all of them too.
// Known gap: U+FFFD compared with U+FFFF or U+10FFFD itself.
const (
	replacementCharacter = "\uFFFD"
	highStandIn          = "\U0010FFFD"
)

// LocaleCompare is left.localeCompare(right) under Node's default (ICU root) collation: -1, 0 or 1.
func LocaleCompare(left, right string) int {
	left, right = strings.ReplaceAll(left, replacementCharacter, highStandIn), strings.ReplaceAll(right, replacementCharacter, highStandIn)
	collator := collators.Get().(*collate.Collator)
	defer collators.Put(collator)
	return collator.CompareString(left, right)
}

// englishCollators pools English collators without Numeric for segment-by-segment numeric comparison.
// golang.org/x/text/collate's collate.Numeric mishandles all-zero digit runs followed by non-digits
// (e.g. "0000_init" sorting after "0001_add"), whereas ICU numeric collation orders them by value (0 < 1).
var englishCollators = sync.Pool{New: func() any { return collate.New(language.English) }}

// LocaleCompareNumeric is left.localeCompare(right, 'en', { numeric: true }): -1, 0 or 1.
func LocaleCompareNumeric(left, right string) int {
	left, right = strings.ReplaceAll(left, replacementCharacter, highStandIn), strings.ReplaceAll(right, replacementCharacter, highStandIn)
	collator := englishCollators.Get().(*collate.Collator)
	defer englishCollators.Put(collator)
	i, j := 0, 0
	for i < len(left) && j < len(right) {
		ld := isASCIIDigit(left[i])
		rd := isASCIIDigit(right[j])
		if ld && rd {
			li := scanASCIIDigits(left, i)
			rj := scanASCIIDigits(right, j)
			if c := compareNumericRun(left[i:li], right[j:rj]); c != 0 {
				return c
			}
			i, j = li, rj
			continue
		}
		if ld != rd {
			return collator.CompareString(left[i:], right[j:])
		}
		li := scanNonASCIIDigits(left, i)
		rj := scanNonASCIIDigits(right, j)
		if c := collator.CompareString(left[i:li], right[j:rj]); c != 0 {
			return c
		}
		i, j = li, rj
	}
	if i < len(left) {
		return 1
	}
	if j < len(right) {
		return -1
	}
	return 0
}

func isASCIIDigit(b byte) bool { return b >= '0' && b <= '9' }

func scanASCIIDigits(s string, start int) int {
	i := start
	for i < len(s) && isASCIIDigit(s[i]) {
		i++
	}
	return i
}

func scanNonASCIIDigits(s string, start int) int {
	i := start
	for i < len(s) && !isASCIIDigit(s[i]) {
		i++
	}
	return i
}

func compareNumericRun(left, right string) int {
	left = strings.TrimLeft(left, "0")
	right = strings.TrimLeft(right, "0")
	if len(left) != len(right) {
		if len(left) < len(right) {
			return -1
		}
		return 1
	}
	return strings.Compare(left, right)
}
