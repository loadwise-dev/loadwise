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

// numericCollators pools collators that order digit runs by value.
var numericCollators = sync.Pool{New: func() any { return collate.New(language.English, collate.Numeric) }}

// LocaleCompareNumeric is left.localeCompare(right, 'en', { numeric: true }): -1, 0 or 1.
func LocaleCompareNumeric(left, right string) int {
	left, right = strings.ReplaceAll(left, replacementCharacter, highStandIn), strings.ReplaceAll(right, replacementCharacter, highStandIn)
	collator := numericCollators.Get().(*collate.Collator)
	defer numericCollators.Put(collator)
	return collator.CompareString(left, right)
}
