package syntaxops

import (
	"unicode/utf16"
	"unicode/utf8"
)

// The compiler counts bytes, Node counts UTF-16 units. An ASCII prefix has identical offsets and an
// ASCII suffix has a constant difference. Only the span between them needs a lookup table.
type utf16Offsets struct {
	length int
	start  int
	units  []int
}

func utf16OffsetsOf(text string) utf16Offsets {
	start, end := 0, len(text)
	for start < end && text[start] < utf8.RuneSelf {
		start++
	}
	if start == end {
		return utf16Offsets{length: end, start: start}
	}
	for end > start && text[end-1] < utf8.RuneSelf {
		end--
	}
	units := make([]int, end-start+1)
	position := start
	for index := start; index < end; {
		if text[index] < utf8.RuneSelf {
			units[index-start] = position
			index++
			position++
			continue
		}
		character, width := utf8.DecodeRuneInString(text[index:])
		for runeEnd := index + width; index < runeEnd; index++ {
			units[index-start] = position
		}
		position += utf16.RuneLen(character)
	}
	units[end-start] = position
	return utf16Offsets{length: len(text), start: start, units: units}
}

func (offsets utf16Offsets) at(byteOffset int) int {
	position := min(max(byteOffset, 0), offsets.length)
	if position <= offsets.start {
		return position
	}
	relative := position - offsets.start
	known := min(relative, len(offsets.units)-1)
	return offsets.units[known] + (relative - known)
}
