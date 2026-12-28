package secmisc

import (
	"sort"
	"unicode/utf8"
)

// UnitText is a text read by JavaScript string offsets (UTF-16 units), which is what the YAML parser's ranges and the
// reported offsets are. Converting one offset reads the text from its start, which is quadratic for a file with many
// scripts, so the positions are read once.
type UnitText struct {
	text string
	// byteOffsets is the byte offset of each unit, and the text's length after the last one. Nil for an ASCII text,
	// whose bytes are its units.
	byteOffsets []int
}

// NewUnitText reads the positions of the text.
func NewUnitText(text string) *UnitText {
	ascii := 0
	for ascii < len(text) && text[ascii] < utf8.RuneSelf {
		ascii++
	}
	if ascii == len(text) {
		return &UnitText{text: text}
	}
	byteOffsets := make([]int, 0, len(text)+1)
	for index, character := range text {
		byteOffsets = append(byteOffsets, index)
		if character > 0xFFFF {
			byteOffsets = append(byteOffsets, index)
		}
	}
	return &UnitText{text: text, byteOffsets: append(byteOffsets, len(text))}
}

// Length is text.length.
func (source *UnitText) Length() int {
	if source.byteOffsets == nil {
		return len(source.text)
	}
	return len(source.byteOffsets) - 1
}

// ByteOffset is the byte offset of a unit offset, which is clamped to the text.
func (source *UnitText) ByteOffset(unit int) int {
	unit = min(max(unit, 0), source.Length())
	if source.byteOffsets == nil {
		return unit
	}
	return source.byteOffsets[unit]
}

// Slice is text.slice(start, end) for offsets that are not negative.
func (source *UnitText) Slice(start int, end int) string {
	from, to := source.ByteOffset(start), source.ByteOffset(end)
	if from >= to {
		return ""
	}
	return source.text[from:to]
}

// UnitOffset is the unit offset of the byte that lies byteOffset bytes after the unit offset `from`.
func (source *UnitText) UnitOffset(from int, byteOffset int) int {
	target := source.ByteOffset(from) + byteOffset
	if source.byteOffsets == nil {
		return target
	}
	return sort.SearchInts(source.byteOffsets, target)
}
