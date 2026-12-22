// Port of lib/performance/sql/locations.ts.
package sql

import (
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// Positions are 1-based line and 1-based UTF-16 column (what editors and the TypeScript API
// report).
//
// Offsets into SQL text are UTF-8 byte offsets in this package, as everywhere in the engine (the TypeScript uses
// UTF-16 character offsets). Character offsets stay available where the TypeScript API takes them
// (fromCharOffset, positionInTemplate).

type positionIndex struct {
	text           string
	textLength     int
	lineStartChars []int
	lineStartBytes []int
	totalBytes     int
	// checkpoints are character boundaries at least checkpointSpacing bytes apart, so that a lookup does not walk a
	// long line from its start.
	checkpoints []checkpoint
}

type checkpoint struct{ byteOffset, charOffset int }

const checkpointSpacing = 256

type lineStarts struct {
	lineStartChars []int
	lineStartBytes []int
	totalBytes     int
	textLength     int
	checkpoints    []checkpoint
}

func collectLineStarts(text string) lineStarts {
	lineStartChars := []int{0}
	lineStartBytes := []int{0}
	charOffset := 0
	checkpoints := []checkpoint{{}}
	for byteOffset, character := range text {
		if byteOffset-checkpoints[len(checkpoints)-1].byteOffset >= checkpointSpacing {
			checkpoints = append(checkpoints, checkpoint{byteOffset: byteOffset, charOffset: charOffset})
		}
		charOffset += utf16Width(character)
		if character == '\n' {
			lineStartChars = append(lineStartChars, charOffset)
			lineStartBytes = append(lineStartBytes, byteOffset+1)
		}
	}
	return lineStarts{lineStartChars: lineStartChars, lineStartBytes: lineStartBytes, totalBytes: len(text), textLength: charOffset, checkpoints: checkpoints}
}

// FindLineIndex is findLineIndex: the index of the last line start at or before the offset.
func FindLineIndex(lineStarts []int, offset int) int {
	low := 0
	high := len(lineStarts) - 1
	for low < high {
		middle := (low + high + 1) >> 1
		if lineStarts[middle] <= offset {
			low = middle
		} else {
			high = middle - 1
		}
	}
	return low
}

func utf8Length(codePoint rune) int {
	if codePoint < 0x80 {
		return 1
	}
	if codePoint < 0x800 {
		return 2
	}
	if codePoint < 0x10000 {
		return 3
	}
	return 4
}

// Precomputed once per file so each lookup is a binary search plus a walk within one line.
func createPositionIndex(text string) *positionIndex {
	starts := collectLineStarts(text)
	return &positionIndex{
		text:           text,
		textLength:     starts.textLength,
		lineStartChars: starts.lineStartChars,
		lineStartBytes: starts.lineStartBytes,
		totalBytes:     starts.totalBytes,
		checkpoints:    starts.checkpoints,
	}
}

func (index *positionIndex) fromCharOffset(charOffset int) model.SourcePosition {
	clamped := max(0, min(charOffset, index.textLength))
	lineIndex := FindLineIndex(index.lineStartChars, clamped)
	return model.SourcePosition{Line: lineIndex + 1, Column: clamped - index.lineStartChars[lineIndex] + 1}
}

func (index *positionIndex) byteToCharOffset(byteOffset int) int {
	if byteOffset >= index.totalBytes {
		return index.textLength
	}
	lineIndex := FindLineIndex(index.lineStartBytes, max(0, byteOffset))
	bytes := index.lineStartBytes[lineIndex]
	charOffset := index.lineStartChars[lineIndex]
	after := sort.Search(len(index.checkpoints), func(at int) bool { return index.checkpoints[at].byteOffset > byteOffset })
	if after > 0 && index.checkpoints[after-1].byteOffset > bytes {
		bytes, charOffset = index.checkpoints[after-1].byteOffset, index.checkpoints[after-1].charOffset
	}
	for charOffset < index.textLength && bytes < byteOffset {
		codePoint, width := utf8.DecodeRuneInString(index.text[bytes:])
		bytes += width
		charOffset += utf16Width(codePoint)
	}
	return charOffset
}

func (index *positionIndex) fromByteOffset(byteOffset int) model.SourcePosition {
	return index.fromCharOffset(index.byteToCharOffset(byteOffset))
}

// byteOffsetToPosition of locations.ts. The TypeScript caches the last indexed text in module state; the Go port has
// no package-level mutable state, so the index is built per call.
func byteOffsetToPosition(text string, byteOffset int) model.SourcePosition {
	return createPositionIndex(text).fromByteOffset(byteOffset)
}

// literalStart is the position of the first character of the raw template text (after the
// backtick).
func positionInTemplate(literalStart model.SourcePosition, rawText string, charOffset int) model.SourcePosition {
	before := jskit.Slice(rawText, 0, max(0, charOffset))
	lastNewline := jskit.LastIndexOf(before, "\n")
	if lastNewline == -1 {
		return model.SourcePosition{Line: literalStart.Line, Column: literalStart.Column + jskit.Length(before)}
	}
	lineBreaks := strings.Count(before, "\n")
	return model.SourcePosition{Line: literalStart.Line + lineBreaks, Column: jskit.Length(before) - lastNewline}
}

// utf16Width is the number of UTF-16 code units of a code point.
func utf16Width(character rune) int {
	if character >= 0x10000 {
		return 2
	}
	return 1
}
