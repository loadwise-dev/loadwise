package syntaxops

import (
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Node counts offsets in UTF-16 code units and the compiler in bytes. utf16Offsets answers many conversions over one
// text without rereading it for each.
type utf16Offsets struct {
	units []int
}

func utf16OffsetsOf(text string) utf16Offsets {
	units := make([]int, len(text)+1)
	position := 0
	for index, character := range text {
		size := utf8.RuneLen(character)
		if size < 0 {
			size = 1
		}
		for inner := index; inner < index+size && inner < len(text); inner++ {
			units[inner] = position
		}
		position += tsx.UTF16Len(string(character))
	}
	units[len(text)] = position
	return utf16Offsets{units}
}

func (offsets utf16Offsets) at(byteOffset int) int {
	return offsets.units[min(max(byteOffset, 0), len(offsets.units)-1)]
}
