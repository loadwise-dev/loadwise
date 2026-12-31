package jskit

import (
	"fmt"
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

// LocaleCompareNumeric is left.localeCompare(right, 'en', { numeric: true }): -1, 0 or 1. English has no rules of its
// own, so it is the root collation of LocaleCompare. The collate.Numeric option is not used: it mishandles all-zero
// digit runs followed by other characters ("0000_init" sorts after "0001_add").
func LocaleCompareNumeric(left, right string) int {
	return LocaleCompare(numbersByLength(left), numbersByLength(right))
}

// numberLengthDigits is enough for the digit count of any number in a name.
const numberLengthDigits = 6

// numbersByLength puts the length of each number before its digits and drops leading zeros, so that a comparison of
// digits orders numbers by value. The text has to be compared whole: a difference in case or accent only counts when
// no letter or number after it differs.
func numbersByLength(text string) string {
	var keyed strings.Builder
	for index := 0; index < len(text); {
		if !isASCIIDigit(text[index]) {
			keyed.WriteByte(text[index])
			index++
			continue
		}
		start := index
		for index < len(text) && isASCIIDigit(text[index]) {
			index++
		}
		digits := strings.TrimLeft(text[start:index], "0")
		fmt.Fprintf(&keyed, "%0*d%s", numberLengthDigits, len(digits), digits)
	}
	return keyed.String()
}

func isASCIIDigit(character byte) bool { return character >= '0' && character <= '9' }
