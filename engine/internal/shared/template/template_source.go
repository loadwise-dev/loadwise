// Port of lib/accessibility/template-source.ts.
// The text of one file as the tokenizer sees it: a read-only region with offset lookups, plus the small character
// predicates the markup and attribute scanners share.
package template

import (
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// charAt is `text[index]` for the ASCII characters the scanners compare against: the byte at the index, or 0 where
// the TS reads undefined. Every comparison of the TS is against an ASCII character, which a UTF-8 byte of a
// multi-byte character never equals.
func charAt(text string, index int) byte {
	if index < 0 || index >= len(text) {
		return 0
	}
	return text[index]
}

// isJavaScriptSpace is `/\s/.test(text[index])`: the character starting at the byte offset is white space or a line
// terminator. The second result is the width of that character in bytes.
func isJavaScriptSpace(text string, index int) (bool, int) {
	if index < 0 || index >= len(text) {
		return false, 0
	}
	character, width := utf8.DecodeRuneInString(text[index:])
	return jskit.IsWhitespace(character), width
}

// LineStartOffsets is lineStartOffsets: 0 and the offset after every `\n`. The offsets are UTF-8 byte offsets.
func LineStartOffsets(text string) []int {
	offsets := []int{0}
	for index := 0; index < len(text); index++ {
		if text[index] == '\n' {
			offsets = append(offsets, index+1)
		}
	}
	return offsets
}

func isWhitespace(character byte) bool {
	return character == ' ' || character == '\n' || character == '\t' || character == '\r' || character == '\f'
}

// HtmlCommentEnd is htmlCommentEnd: the offset after a comment, including HTML's abrupt empty comments, or -1 if
// unclosed.
func HtmlCommentEnd(text string, start int) int {
	body := start + len("<!--")
	if charAt(text, body) == '>' {
		return body + 1
	}
	if body <= len(text) && strings.HasPrefix(text[body:], "->") {
		return body + 2
	}
	if body > len(text) {
		return -1
	}
	end := strings.Index(text[body:], "-->")
	if end == -1 {
		return -1
	}
	return body + end + len("-->")
}

// TemplateSource is the region `[0, End)` of one file. `Text` is always the full text of the file, so every position
// refers to it and a Vue `<template>` block or an inline Angular template is addressed by its region rather than
// sliced out.
type TemplateSource struct {
	Text           string
	End            int
	sourcePosition PositionAt
	lineStarts     []int
	isASCII        bool
	// unitMarks is set for non-ASCII text only, so that a column costs a few bytes of decoding, not its whole line.
	unitMarks         []unitMark
	lastIndexByNeedle map[string]int
}

func newTemplateSource(text string, end int, sourcePosition PositionAt) *TemplateSource {
	source := &TemplateSource{Text: text, End: end, sourcePosition: sourcePosition, lastIndexByNeedle: map[string]int{}}
	if sourcePosition == nil {
		source.lineStarts = LineStartOffsets(text)
		source.isASCII = utf8.RuneCountInString(text) == len(text)
		if !source.isASCII {
			source.unitMarks = unitMarksOf(text)
		}
	}
	return source
}

// indexWithin is the offset of `needle` at or after `from`, or -1 when the region does not hold it.
func (s *TemplateSource) indexWithin(needle string, from int) int {
	// Once no `needle` remains past `from`, every later search for it is answered without scanning to the end again.
	lastIndex, known := s.lastIndexByNeedle[needle]
	if !known {
		lastIndex = strings.LastIndex(s.Text, needle)
		s.lastIndexByNeedle[needle] = lastIndex
	}
	if from > lastIndex {
		return -1
	}
	index := strings.Index(s.Text[from:], needle)
	if index == -1 {
		return -1
	}
	index += from
	if index+len(needle) > s.End {
		return -1
	}
	return index
}

// skipUntil consumes `from` up to just past `closer`, or to the region end when it never comes.
func (s *TemplateSource) skipUntil(closer string, from int) int {
	close := s.indexWithin(closer, from)
	if close == -1 {
		return s.End
	}
	return close + len(closer)
}

// lineAndColumn is the 1-based line and column of `offset`, or the caller's mapping when the dialect supplies one.
// The column counts UTF-16 units, as the TypeScript's string offsets do.
func (s *TemplateSource) lineAndColumn(offset int) LineColumn {
	if s.sourcePosition != nil {
		return s.sourcePosition(offset)
	}
	low := 0
	high := len(s.lineStarts) - 1
	for low < high {
		middle := (low + high + 1) / 2
		if s.lineStarts[middle] <= offset {
			low = middle
		} else {
			high = middle - 1
		}
	}
	lineStart := s.lineStarts[low]
	column := offset - lineStart + 1
	if !s.isASCII {
		column = s.unitsBefore(offset) - s.unitsBefore(lineStart) + 1
	}
	return LineColumn{Line: low + 1, Column: column}
}

const unitMarkStride = 64

// unitMark is the number of UTF-16 units before a byte offset that starts a character.
type unitMark struct{ offset, units int }

// unitMarksOf holds at index k the last character start at or before byte k*unitMarkStride.
func unitMarksOf(text string) []unitMark {
	marks := make([]unitMark, 0, len(text)/unitMarkStride+1)
	units := 0
	for index := 0; index < len(text); {
		_, width := utf8.DecodeRuneInString(text[index:])
		for len(marks)*unitMarkStride < index+width {
			marks = append(marks, unitMark{index, units})
		}
		units += tsx.UTF16Len(text[index : index+width])
		index += width
	}
	if len(marks)*unitMarkStride <= len(text) {
		marks = append(marks, unitMark{len(text), units})
	}
	return marks
}

// unitsBefore is `tsx.UTF16Len(s.Text[:offset])`, also for an offset inside a character.
func (s *TemplateSource) unitsBefore(offset int) int {
	mark := s.unitMarks[offset/unitMarkStride]
	return mark.units + tsx.UTF16Len(s.Text[mark.offset:offset])
}
