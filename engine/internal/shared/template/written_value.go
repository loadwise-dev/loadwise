package template

import (
	"regexp"
	"strings"
	"unicode/utf16"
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
	split := linesOf(document)
	if line < 1 || line > len(split.lines) {
		return ""
	}
	return document.Text[split.starts[line-1]+byteOffsetOfColumn(split.lines[line-1], column):]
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
	written := TextFrom(document, attribute.Line, attribute.Column)
	// The name and the `=` stand on the attribute's own line.
	firstLine, _, _ := strings.Cut(written, "\n")
	start := writtenAttributeStart.FindString(firstLine)
	if start == "" || start == firstLine {
		return ""
	}
	rest := written[len(start):]
	switch quote := rest[0]; quote {
	case '"', '\'':
		value, _, closed := strings.Cut(firstLine[len(start)+1:], string(quote))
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
	depth := 0
	var quote byte
	for index := 0; index < len(text); index++ {
		switch character := text[index]; {
		case quote != 0:
			if character == '\\' {
				index++
			} else if character == quote {
				quote = 0
			}
		case character == '"' || character == '\'' || character == '`':
			quote = character
		case character == '{':
			depth++
		case character == '}':
			depth--
			if depth == 0 {
				return text[1:index]
			}
		}
	}
	return ""
}
