package jskit

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
)

// CompareStrings is `left < right` / `left > right` on strings: UTF-16 code unit order. It differs from Go's byte
// order only when an astral character (a surrogate pair, first unit D800-DBFF) meets U+E000-U+FFFF: the pair sorts first.
func CompareStrings(left, right string) int {
	for len(left) > 0 && len(right) > 0 {
		leftRune, leftSize := utf8.DecodeRuneInString(left)
		rightRune, rightSize := utf8.DecodeRuneInString(right)
		if leftRune != rightRune {
			return compareRunes(leftRune, rightRune)
		}
		left, right = left[leftSize:], right[rightSize:]
	}
	switch {
	case len(left) == len(right):
		return 0
	case len(left) == 0:
		return -1
	}
	return 1
}

// compareRunes is CompareStrings for the first two characters that differ.
func compareRunes(leftRune, rightRune rune) int {
	leftAstral, rightAstral := leftRune >= 0x10000, rightRune >= 0x10000
	if leftAstral != rightAstral {
		// The astral side starts with a high surrogate: above everything under U+D800, below U+E000 and up.
		basic := leftRune
		if leftAstral {
			basic = rightRune
		}
		if leftAstral == (basic >= 0xE000) {
			return -1
		}
		return 1
	}
	if leftRune < rightRune {
		return -1
	}
	return 1
}

// SortStrings is values.sort() with no comparator.
func SortStrings(values []string) {
	slices.SortStableFunc(values, CompareStrings)
}

// SortStable is values.sort(compare): JavaScript's sort is stable.
func SortStable[T any](values []T, compare func(left, right T) int) {
	slices.SortStableFunc(values, compare)
}

// IsWhitespace reports whether JavaScript trims the character: WhiteSpace plus LineTerminator (so U+FEFF and
// U+2028/2029 are in; U+0085 and U+180E are out).
func IsWhitespace(character rune) bool {
	switch character {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return character >= 0x2000 && character <= 0x200A
}

func Trim(text string) string      { return strings.TrimFunc(text, IsWhitespace) }
func TrimStart(text string) string { return strings.TrimLeftFunc(text, IsWhitespace) }
func TrimEnd(text string) string   { return strings.TrimRightFunc(text, IsWhitespace) }

// IsASCII reports whether every byte of text is an ASCII byte.
func IsASCII(text string) bool {
	for index := 0; index < len(text); index++ {
		if text[index] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// ToLowerCase is text.toLowerCase(): full Unicode mapping (İ becomes i + U+0307, a word-final Σ becomes ς), not locale.
func ToLowerCase(text string) string {
	if IsASCII(text) {
		return strings.ToLower(text)
	}
	return cases.Lower(language.Und).String(text)
}

// ToUpperCase is text.toUpperCase(): full Unicode mapping (ß becomes SS, ǅ becomes Ǆ), not locale.
func ToUpperCase(text string) string {
	if IsASCII(text) {
		return strings.ToUpper(text)
	}
	return cases.Upper(language.Und).String(text)
}

// Normalize is text.normalize(form) for "NFC", "NFD", "NFKC" and "NFKD". Any other form panics, where JavaScript
// throws a RangeError.
func Normalize(text string, form string) string {
	switch form {
	case "NFC":
		return norm.NFC.String(text)
	case "NFD":
		return norm.NFD.String(text)
	case "NFKC":
		return norm.NFKC.String(text)
	case "NFKD":
		return norm.NFKD.String(text)
	}
	panic("jskit: invalid normalization form " + form)
}

// Length is text.length.
func Length(text string) int {
	return tsx.UTF16Len(text)
}

// Slice is text.slice(start, end). Pass end < 0 only for a real negative index; use SliceFrom for text.slice(start).
func Slice(text string, start int, end int) string {
	return tsx.Slice(text, start, end)
}

// SliceFrom is text.slice(start).
func SliceFrom(text string, start int) string {
	return tsx.SliceFrom(text, start)
}

// Substring is text.substring(start, end): negative offsets become 0 and swapped bounds are put in order.
func Substring(text string, start int, end int) string {
	// Slice already clamps the upper bound, even when a short prefix of a large file is requested.
	from, to := max(start, 0), max(end, 0)
	if from > to {
		from, to = to, from
	}
	return Slice(text, from, to)
}

// CharAt is text.charAt(index): the one UTF-16 unit at the index, or "" when out of range. A unit that is half of a
// surrogate pair cannot be a Go string and comes back as U+FFFD.
func CharAt(text string, index int) string {
	if index < 0 {
		return ""
	}
	units := 0
	for _, character := range text {
		width := 1
		if character >= 0x10000 {
			width = 2
		}
		if index < units+width {
			if width == 2 {
				return string(utf8.RuneError)
			}
			return string(character)
		}
		units += width
	}
	return ""
}

// IndexOf is text.indexOf(search): a UTF-16 index, or -1.
func IndexOf(text string, search string) int {
	byteIndex := strings.Index(text, search)
	if byteIndex < 0 {
		return -1
	}
	return tsx.UTF16Offset(text, byteIndex)
}

// LastIndexOf is text.lastIndexOf(search): a UTF-16 index, or -1.
func LastIndexOf(text string, search string) int {
	byteIndex := strings.LastIndex(text, search)
	if byteIndex < 0 {
		return -1
	}
	return tsx.UTF16Offset(text, byteIndex)
}

// PadStart is text.padStart(targetLength, pad).
func PadStart(text string, targetLength int, pad string) string {
	return padding(text, targetLength, pad) + text
}

func padding(text string, targetLength int, pad string) string {
	missing := targetLength - Length(text)
	padLength := Length(pad)
	if missing <= 0 || padLength == 0 {
		return ""
	}
	filler := strings.Repeat(pad, missing/padLength)
	return filler + Slice(pad, 0, missing%padLength)
}

// IsASCIIDigits is `/^\d+$/.test(text)`.
func IsASCIIDigits(text string) bool {
	if text == "" {
		return false
	}
	for index := 0; index < len(text); index++ {
		if !isASCIIDigit(text[index]) {
			return false
		}
	}
	return true
}

// SplitLines is `text.split(/\r?\n/)`.
func SplitLines(text string) []string {
	lines := strings.Split(text, "\n")
	for index := 0; index < len(lines)-1; index++ {
		lines[index] = strings.TrimSuffix(lines[index], "\r")
	}
	return lines
}

// NodeExtname is path.extname with either separator ending the directory part.
func NodeExtname(file string) string {
	if len(file) >= 2 && file[1] == ':' && (file[0] >= 'A' && file[0] <= 'Z' || file[0] >= 'a' && file[0] <= 'z') {
		file = file[2:]
	}
	file = strings.TrimRight(file, `/\`)
	base := file[strings.LastIndexAny(file, `/\`)+1:]
	dot := strings.LastIndexByte(base, '.')
	if dot <= 0 || base == ".." {
		return ""
	}
	return base[dot:]
}
