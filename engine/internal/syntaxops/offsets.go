package syntaxops

import (
	"unicode/utf16"
	"unicode/utf8"
)

// Node counts offsets in UTF-16 code units and the compiler in bytes. utf16Offsets answers many conversions over one
// text without rereading it for each.
type utf16Offsets struct {
	units []int
}

func utf16OffsetsOf(text string) utf16Offsets {
	units := make([]int, len(text)+1)
	position := 0
	for index := 0; index < len(text); {
		if text[index] < utf8.RuneSelf {
			units[index] = position
			index++
			position++
			continue
		}
		character, width := utf8.DecodeRuneInString(text[index:])
		for end := index + width; index < end; index++ {
			units[index] = position
		}
		position += utf16.RuneLen(character)
	}
	units[len(text)] = position
	return utf16Offsets{units}
}

func (offsets utf16Offsets) at(byteOffset int) int {
	return offsets.units[min(max(byteOffset, 0), len(offsets.units)-1)]
}
