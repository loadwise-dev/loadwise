package template

import (
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

var writtenAttributeStart = regexp.MustCompile(`^[^\s=]+\s*=\s*`)

type documentLines struct {
	lines []string
	// starts is the byte offset of each line in the text.
	starts []int
}

type linesKey struct{}

func linesOf(document *MarkupDocument) documentLines {
	return document.Memo(linesKey{}, func() any {
		split := documentLines{lines: strings.Split(document.Text, "\n")}
		offset := 0
		for _, line := range split.lines {
			split.starts = append(split.starts, offset)
			offset += len(line) + 1
		}
		return split
	}).(documentLines)
}

// Lines are the document's lines, split once.
func Lines(document *MarkupDocument) []string {
	return linesOf(document).lines
}

// TextFrom is the document from a position to its end; "" when the line does not exist. The column counts UTF-16 units
// from 1, as findings do.
func TextFrom(document *MarkupDocument, line int, column int) string {
	remaining, _ := textAtColumn(document, line, column)
	return remaining
}

type lineMarksKey int

type lineIndex struct {
	mu           sync.Mutex
	asciiStrides int
	marks        []unitMark
}

// Record the first rune boundary at or after each stride of UTF-16 units.
// A stride inside a surrogate pair rounds forward, just like byteOffsetOfColumn.
func (index *lineIndex) markAt(text string, stride int) unitMark {
	index.mu.Lock()
	defer index.mu.Unlock()
	for index.asciiStrides+len(index.marks) < stride {
		mark := unitMark{offset: index.asciiStrides * unitMarkStride, units: index.asciiStrides * unitMarkStride}
		if len(index.marks) != 0 {
			mark = index.marks[len(index.marks)-1]
		}
		target := (index.asciiStrides + len(index.marks) + 1) * unitMarkStride
		for mark.units < target {
			if mark.offset == len(text) {
				return mark
			}
			character, width := utf8.DecodeRuneInString(text[mark.offset:])
			mark.offset += width
			mark.units += utf16.RuneLen(character)
		}
		if mark.offset == mark.units {
			index.asciiStrides++
		} else {
			index.marks = append(index.marks, mark)
		}
	}
	if stride <= index.asciiStrides {
		return unitMark{offset: stride * unitMarkStride, units: stride * unitMarkStride}
	}
	return index.marks[stride-index.asciiStrides-1]
}

// Return both suffixes so attribute reads never search the rest of a long line for a newline.
func textAtColumn(document *MarkupDocument, line, column int) (remaining, firstLine string) {
	split := linesOf(document)
	if line < 1 || line > len(split.lines) {
		return "", ""
	}
	text := split.lines[line-1]
	offset := lineColumnOffset(document, text, line, column)
	return document.Text[split.starts[line-1]+offset:], text[offset:]
}

// A short prefix costs less to decode directly than to allocate an index.
// Rules may read later columns out of order or concurrently.
func lineColumnOffset(document *MarkupDocument, text string, line, column int) int {
	const directColumns = 2 * unitMarkStride
	if column <= directColumns {
		return byteOffsetOfColumn(text, column)
	}
	if column > len(text) {
		return len(text)
	}
	index := document.Memo(lineMarksKey(line), func() any { return &lineIndex{} }).(*lineIndex)
	mark := index.markAt(text, (column-1)/unitMarkStride)
	return mark.offset + byteOffsetOfColumn(text[mark.offset:], column-mark.units)
}

func byteOffsetOfColumn(line string, column int) int {
	units := 0
	for offset, character := range line {
		if units >= column-1 {
			return offset
		}
		units += utf16.RuneLen(character)
	}
	return len(line)
}

// WrittenValue is what the source writes after an attribute's `=`: the text between the quotes, or between the outer
// braces, which may span lines. "" when the source shows neither.
func WrittenValue(document *MarkupDocument, attribute *MarkupAttribute) string {
	if attribute == nil {
		return ""
	}
	// The name and the `=` stand on the attribute's own line.
	written, firstLine := textAtColumn(document, attribute.Line, attribute.Column)
	start := writtenAttributeStart.FindString(firstLine)
	if start == "" || start == firstLine {
		return ""
	}
	rest := written[len(start):]
	switch quote := rest[0]; quote {
	case '"', '\'':
		value, _, closed := strings.Cut(rest[1:], string(quote))
		if !closed {
			return ""
		}
		return value
	case '{':
		return bracedContent(rest)
	}
	return ""
}

// bracedContent is what the braces opening the text enclose. Braces inside a string do not count.
func bracedContent(text string) string {
	// A value that exhausts the scanner's budget is unknown to the caller.
	defer func() {
		if failure := recover(); failure != nil {
			if _, exhausted := failure.(*TemplateBraceBudgetError); !exhausted {
				panic(failure)
			}
		}
	}()
	if end := SvelteBraceEnd(text, 0, len(text), nil); end > 0 {
		return text[1:end]
	}
	return ""
}
