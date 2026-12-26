package migrations

import "unicode/utf8"

// sourceText converts between the UTF-8 byte offsets of Go strings and the UTF-16 offsets JavaScript string positions
// use, and maps a UTF-16 offset to a 1-based line and UTF-16 column (createPositionIndex(text).fromCharOffset).
type sourceText struct {
	text string
	// units[byteOffset] is the UTF-16 length of text[:byteOffset] for every rune boundary and len(text). It is nil for
	// ASCII text, where the two offsets are the same.
	units      []int
	lineStarts []int
}

func isASCII(text string) bool {
	for index := range len(text) {
		if text[index] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func newSourceText(text string) *sourceText {
	if isASCII(text) {
		source := &sourceText{text: text, lineStarts: []int{0}}
		for index := range len(text) {
			if text[index] == '\n' {
				source.lineStarts = append(source.lineStarts, index+1)
			}
		}
		return source
	}
	source := &sourceText{text: text, units: make([]int, len(text)+1), lineStarts: []int{0}}
	count := 0
	for index, character := range text {
		source.units[index] = count
		width := utf8.RuneLen(character)
		if character == utf8.RuneError {
			_, width = utf8.DecodeRuneInString(text[index:])
		}
		for inner := index + 1; inner < index+width; inner++ {
			source.units[inner] = count
		}
		if character >= 0x10000 {
			count += 2
		} else {
			count++
		}
		if character == '\n' {
			source.lineStarts = append(source.lineStarts, count)
		}
	}
	source.units[len(text)] = count
	return source
}

func (s *sourceText) length() int { return s.charOffset(len(s.text)) }

// charOffset is the UTF-16 offset of a byte offset.
func (s *sourceText) charOffset(byteOffset int) int {
	clamped := max(0, min(byteOffset, len(s.text)))
	if s.units == nil {
		return clamped
	}
	return s.units[clamped]
}

// byteOffset is the byte offset of the first rune that starts at or after a UTF-16 offset. The bytes inside a rune
// share the rune's start offset, so the first byte reaching charOffset starts a rune.
func (s *sourceText) byteOffset(charOffset int) int {
	low, high := 0, len(s.text)
	if s.units == nil {
		return max(low, min(charOffset, high))
	}
	for low < high {
		middle := (low + high) / 2
		if s.units[middle] < charOffset {
			low = middle + 1
		} else {
			high = middle
		}
	}
	return low
}

type sourcePosition struct {
	line   float64
	column float64
}

// position is fromCharOffset.
func (s *sourceText) position(charOffset int) sourcePosition {
	clamped := max(0, min(charOffset, s.length()))
	low, high := 0, len(s.lineStarts)-1
	for low < high {
		middle := (low + high + 1) >> 1
		if s.lineStarts[middle] <= clamped {
			low = middle
		} else {
			high = middle - 1
		}
	}
	return sourcePosition{line: float64(low + 1), column: float64(clamped - s.lineStarts[low] + 1)}
}

// parserOffset is createPositionIndex(text).byteToCharOffset for a parser location, a UTF-8 byte offset: an offset
// inside a character advances to the character's end.
func (s *sourceText) parserOffset(byteOffset int) int {
	for byteOffset > 0 && byteOffset < len(s.text) && !utf8.RuneStart(s.text[byteOffset]) {
		byteOffset++
	}
	return s.charOffset(byteOffset)
}
