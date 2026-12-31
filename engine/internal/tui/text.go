// Package tui is `loadwise check --tui`: the interactive browser of a check's findings (lib/shared/tui).
package tui

// text.ts. Its indexes are UTF-16 ones; here they are bytes, which cut at the same places.

import (
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const ellipsis = "…"

// Terminals typically give CJK and emoji two cells, even for a joined emoji sequence.
func isWide(character rune) bool {
	if character < 0x1100 {
		return false
	}
	return character <= 0x115F || character == 0x2329 || character == 0x232A ||
		(character >= 0x2E80 && character <= 0xA4CF) || (character >= 0xA960 && character <= 0xA97C) ||
		(character >= 0xAC00 && character <= 0xD7A3) || (character >= 0xF900 && character <= 0xFAFF) ||
		(character >= 0xFE10 && character <= 0xFE19) || (character >= 0xFE30 && character <= 0xFE6F) ||
		(character >= 0xFF01 && character <= 0xFF60) || (character >= 0xFFE0 && character <= 0xFFE6) ||
		(character >= 0x1B000 && character <= 0x1B2FF) || (character >= 0x20000 && character <= 0x3FFFD)
}

// isComplex is a character that rules out counting one cell per character.
func isComplex(character rune) bool {
	return isWide(character) || character > 0xFFFF ||
		unicodeValue(character)&(flagMark|flagFormat|flagIgnorable|flagEmojiPresentation) != 0
}

// isEmojiSegment is the `emoji` pattern of text.ts, matched anywhere in a cluster.
func isEmojiSegment(segment string) bool {
	var previous rune = -1
	var previousValue uint16
	for index, character := range segment {
		value := unicodeValue(character)
		if value&flagEmojiPresentation != 0 {
			next, _ := utf8.DecodeRuneInString(segment[index+utf8.RuneLen(character):])
			if next != 0xFE0E {
				return true
			}
		}
		if previous >= 0 && character == 0xFE0F && previousValue&flagEmoji != 0 {
			return true
		}
		if character == 0x20E3 && (previous == '#' || previous == '*' || (previous >= '0' && previous <= '9')) {
			return true
		}
		previous, previousValue = character, value
	}
	return false
}

func segmentWidth(segment string) int {
	if len(segment) == 1 {
		return 1 - boolInt(unicodeValue(rune(segment[0]))&(flagMark|flagIgnorable) != 0)
	}
	invisible, wide := true, false
	for _, character := range segment {
		invisible = invisible && unicodeValue(character)&(flagMark|flagIgnorable) != 0
		wide = wide || isWide(character)
	}
	if invisible {
		return 0
	}
	if wide || isEmojiSegment(segment) {
		return 2
	}
	return 1
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

// sanitize is terminalSafe with line breaks and tabs turned into one space.
func sanitize(text string) string {
	safe := system.TerminalSafe(text)
	if !strings.ContainsAny(safe, "\r\n\t") {
		return safe
	}
	var out strings.Builder
	out.Grow(len(safe))
	gap := false
	for index := 0; index < len(safe); index++ {
		switch safe[index] {
		case '\r', '\n', '\t':
			if !gap {
				out.WriteByte(' ')
			}
			gap = true
		default:
			out.WriteByte(safe[index])
			gap = false
		}
	}
	return out.String()
}

// isSimple is text whose characters all take one cell.
func isSimple(text string) bool {
	for _, character := range text {
		if character >= 0x300 && isComplex(character) || character < 0x300 && character >= 0x80 &&
			unicodeValue(character)&(flagMark|flagFormat|flagIgnorable|flagEmojiPresentation) != 0 {
			return false
		}
	}
	return true
}

// simplePrefix looks at the first units UTF-16 units of text: whether all take one cell, and, when text is longer
// than limit units, the byte offset of unit limit-1.
func simplePrefix(text string, limit int) (simple bool, length, cut int) {
	cut = -1
	for index, character := range text {
		if length == limit-1 {
			cut = index
		}
		size := 1
		if character > 0xFFFF {
			size = 2
		}
		// A character the prefix of limit+1 units splits in two is not looked at.
		if length+size > limit+1 {
			return true, length + size, cut
		}
		if character >= 0x80 && isComplex(character) {
			return false, 0, 0
		}
		length += size
	}
	return true, length, cut
}

const unlimited = int(^uint(0) >> 2)

func measure(text string, limit int) (fitted string, cells int) {
	if limit <= 0 {
		return "", 0
	}
	if simple, length, cut := simplePrefix(text, limit); simple {
		if length <= limit {
			return text, length
		}
		return text[:cut] + ellipsis, limit
	}
	clippedEnd, clippedCells := 0, 0
	for index := 0; index < len(text); {
		size := nextCluster(text[index:])
		cells += segmentWidth(text[index : index+size])
		index += size
		if cells > limit {
			return text[:clippedEnd] + ellipsis, clippedCells + 1
		}
		if cells < limit {
			clippedEnd, clippedCells = index, cells
		}
	}
	return text, cells
}

func cellWidth(text string) int {
	_, cells := measure(text, unlimited)
	return cells
}

func fit(text string, width int) string {
	fitted, _ := measure(text, width)
	return fitted
}

func fitTail(text string, width int) string {
	if width <= 0 {
		return ""
	}
	if isSimple(text) {
		start := len(text)
		for kept := 0; start > 0; kept++ {
			if kept == width-1 {
				return clippedTail(text, start)
			}
			_, size := utf8.DecodeLastRuneInString(text[:start])
			start -= size
		}
		return text
	}
	var boundaries []int
	for index := 0; index < len(text); index += nextCluster(text[index:]) {
		boundaries = append(boundaries, index)
	}
	cells, clippedStart, end := 0, len(text), len(text)
	for position := len(boundaries) - 1; position >= 0; position-- {
		start := boundaries[position]
		cells += segmentWidth(text[start:end])
		if cells > width {
			return ellipsis + text[clippedStart:]
		}
		if cells < width {
			clippedStart = start
		}
		end = start
	}
	return text
}

// clippedTail marks the cut before start, unless only one character is left there for the mark to replace.
func clippedTail(text string, start int) string {
	_, size := utf8.DecodeLastRuneInString(text[:start])
	if start-size <= 0 {
		return text
	}
	return ellipsis + text[start:]
}

func padRight(text string, width int) string {
	fitted, cells := measure(text, width)
	return fitted + spaces(width-cells)
}

func spaces(count int) string { return strings.Repeat(" ", max(0, count)) }

// wrapLine wraps text to width cells. Detail is only shown when there is room for at least one wide grapheme.
func wrapLine(text string, width int, breakAtSpaces bool) []string {
	if width < 2 || text == "" {
		return []string{fit(text, width)}
	}
	lines := []string{}
	start := 0
	if isSimple(text) {
		// offsets[i] is the byte offset of character i.
		offsets := make([]int, 0, len(text)+1)
		for index := range text {
			offsets = append(offsets, index)
		}
		count := len(offsets)
		offsets = append(offsets, len(text))
		for at := 0; at+width < count; {
			space := -1
			if breakAtSpaces {
				space = lastSpace(text, offsets[at:at+width+1])
			}
			end := at + width
			if space > 0 {
				end = at + space
			}
			lines = append(lines, text[offsets[at]:offsets[end]])
			at = end
			if space > 0 {
				at++
			}
			start = offsets[at]
		}
	} else {
		lines, start = wrapClusters(text, width, breakAtSpaces)
	}
	if start < len(text) {
		lines = append(lines, text[start:])
	}
	return lines
}

// lastSpace is the index of the last character of the row that is a space, or -1. offsets are the characters' own.
func lastSpace(text string, offsets []int) int {
	for position := len(offsets) - 1; position >= 0; position-- {
		if text[offsets[position]] == ' ' {
			return position
		}
	}
	return -1
}

// wrapClusters is wrapLine for text with wide or joined characters: the full rows, and where the last one starts.
func wrapClusters(text string, width int, breakAtSpaces bool) (lines []string, start int) {
	lines = []string{}
	// Segment once. Keep the cell count after the last break so the next row can reuse it.
	cells, space, throughSpace := 0, -1, 0
	for index := 0; index < len(text); {
		end := index + nextCluster(text[index:])
		segment := text[index:end]
		size := segmentWidth(segment)
		cells += size
		if breakAtSpaces && segment == " " {
			space, throughSpace = index, cells
		}
		if cells > width {
			if space > start {
				lines = append(lines, text[start:space])
				start = space + 1
				cells -= throughSpace
			} else {
				lines = append(lines, text[start:index])
				start = index
				cells = size
			}
		}
		index = end
	}
	return lines, start
}
