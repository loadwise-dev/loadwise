// Package tsx holds the TypeScript compiler API behaviours that typescript-go spells differently or lacks, so ported
// rules read like their TypeScript source. Every function names the API it stands for. Nothing here knows Loadwise.
//
// Positions: typescript-go offsets are bytes of the UTF-8 text; TypeScript offsets are UTF-16 code units. They agree
// only in ASCII files. Never put a raw offset into a finding and never compare an offset with a JavaScript `.length`:
// convert with the helpers below.
package tsx

import (
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
)

// Start is node.getStart(sourceFile): the offset of the node's first token, after leading trivia.
func Start(file *ast.SourceFile, node *ast.Node) int {
	return scanner.GetTokenPosOfNode(node, file, false)
}

// Text is node.getText(sourceFile).
func Text(file *ast.SourceFile, node *ast.Node) string {
	return file.Text()[Start(file, node):node.End()]
}

// FullText is node.getFullText(sourceFile): the text with its leading trivia.
func FullText(file *ast.SourceFile, node *ast.Node) string {
	return file.Text()[node.Pos():node.End()]
}

// NewlineStarts returns the offset of every line start, counting only \n as a line break
// (lib/shared/fix/fix-hunks.ts lineStartsOf).
func NewlineStarts(text string) []int {
	starts := []int{0}
	for offset := 0; ; {
		next := strings.IndexByte(text[offset:], '\n')
		if next < 0 {
			return starts
		}
		offset += next + 1
		starts = append(starts, offset)
	}
}

// LineIndex returns the zero-based index of the line that holds the offset.
func LineIndex(starts []int, position int) int {
	low, high := 0, len(starts)-1
	for low < high {
		middle := (low + high + 1) >> 1
		if starts[middle] <= position {
			low = middle
		} else {
			high = middle - 1
		}
	}
	return low
}

// ECMALine is sourceFile.getLineAndCharacterOfPosition(position).line: zero-based, with TypeScript's line breaks
// (\n, \r\n, a lone \r, U+2028 and U+2029).
func ECMALine(file *ast.SourceFile, position int) int {
	if position < 0 || position > len(file.Text()) {
		// Out of range: keep the panic the line-and-character lookup raises.
		line, _ := scanner.GetECMALineAndUTF16CharacterOfPosition(file, position)
		return line
	}
	return scanner.GetECMALineOfPosition(file, position)
}

// ECMALineAndCharacter is sourceFile.getLineAndCharacterOfPosition(position), both zero-based, the character in
// UTF-16 code units.
func ECMALineAndCharacter(file *ast.SourceFile, position int) (line int, character int) {
	ecmaLine, ecmaCharacter := scanner.GetECMALineAndUTF16CharacterOfPosition(file, position)
	return ecmaLine, int(ecmaCharacter)
}

// UTF16Len is the JavaScript `.length` of the text.
func UTF16Len(text string) int {
	length := 0
	for index := 0; index < len(text); {
		if text[index] < utf8.RuneSelf {
			length++
			index++
			continue
		}
		character, size := utf8.DecodeRuneInString(text[index:])
		index += size
		if character >= 0x10000 {
			length += 2
		} else {
			length++
		}
	}
	return length
}

// UTF16Offset converts a byte offset into the text to the offset JavaScript would report.
func UTF16Offset(text string, byteOffset int) int {
	return UTF16Len(text[:byteOffset])
}

// ByteOffset converts a JavaScript offset to a byte offset. An offset inside a surrogate pair maps to the start of
// that character; one past the end maps to len(text).
func ByteOffset(text string, utf16Offset int) int {
	units := 0
	for index := 0; index < len(text); {
		if units >= utf16Offset {
			return index
		}
		if text[index] < utf8.RuneSelf {
			units++
			index++
			continue
		}
		character, size := utf8.DecodeRuneInString(text[index:])
		if character >= 0x10000 {
			units += 2
			if units > utf16Offset {
				return index
			}
		} else {
			units++
		}
		index += size
	}
	return len(text)
}

// Slice is text.slice(start, end) with JavaScript offsets; negative offsets count from the end, as in JavaScript.
// Pass end < 0 only for a real negative index; use SliceFrom for `text.slice(start)`.
func Slice(text string, start int, end int) string {
	if start >= 0 && end >= 0 {
		// Offsets past the end map to len(text), as clamping to the length would. Both are measured from the start
		// of the text: an offset inside a surrogate pair maps to that character's start.
		if start >= end {
			return ""
		}
		return text[ByteOffset(text, start):ByteOffset(text, end)]
	}
	length := UTF16Len(text)
	clamp := func(offset int) int {
		if offset < 0 {
			offset += length
		}
		return min(max(offset, 0), length)
	}
	from, to := clamp(start), clamp(end)
	if from >= to {
		return ""
	}
	return text[ByteOffset(text, from):ByteOffset(text, to)]
}

// SliceFrom is text.slice(start).
func SliceFrom(text string, start int) string {
	if start >= 0 {
		return text[ByteOffset(text, start):]
	}
	return Slice(text, start, UTF16Len(text))
}
