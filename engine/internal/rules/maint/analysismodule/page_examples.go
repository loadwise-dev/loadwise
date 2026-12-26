package analysismodule

import (
	"slices"
	"strings"
)

type textRange struct{ start, end int }

// pageExamples are the code blocks and HTML comments of a page, in order, read once for all its mentions.
type pageExamples []textRange

// pageReader walks the lines of a page once. A fence closes only on its own character, at least as long, with nothing
// after it, and an HTML comment does not open in code.
type pageReader struct {
	examples pageExamples
	fence    string
	comment  bool
	opened   int
}

func examplesOf(text string) pageExamples {
	var reader pageReader
	for start := 0; start < len(text); {
		end := strings.IndexByte(text[start:], '\n')
		if end < 0 {
			end = len(text) - start - 1
		}
		reader.read(text[start:start+end+1], start)
		start += end + 1
	}
	if reader.fence != "" || reader.comment {
		reader.examples = append(reader.examples, textRange{reader.opened, len(text) + 1})
	}
	return reader.examples
}

func (reader *pageReader) read(line string, start int) {
	marker, rest := fenceMarker(line)
	switch {
	case reader.fence != "":
		if strings.HasPrefix(marker, reader.fence) && strings.TrimSpace(rest) == "" {
			reader.examples = append(reader.examples, textRange{reader.opened, start})
			reader.fence = ""
		}
	case !reader.comment && marker != "" && (marker[0] != '`' || !strings.ContainsRune(rest, '`')):
		reader.fence, reader.opened = marker, start+len(line)
	default:
		reader.readComments(line, start)
	}
}

func (reader *pageReader) readComments(line string, start int) {
	for position := 0; position < len(line); position++ {
		switch {
		case reader.comment:
			if strings.HasPrefix(line[position:], "-->") {
				reader.examples = append(reader.examples, textRange{reader.opened, start + position})
				reader.comment = false
				position += 2
			}
		case line[position] == '`':
			position += codeSpanLength(line[position:]) - 1
		case strings.HasPrefix(line[position:], "<!--"):
			reader.comment, reader.opened = true, start+position+4
			position += 3
		}
	}
}

// fenceMarker is the run of three or more backticks or tildes that begins the line, and what follows it.
func fenceMarker(line string) (marker string, rest string) {
	trimmed := strings.TrimLeft(line, " \t")
	if trimmed == "" || trimmed[0] != '`' && trimmed[0] != '~' {
		return "", ""
	}
	length := len(trimmed) - len(strings.TrimLeft(trimmed, trimmed[:1]))
	if length < 3 {
		return "", ""
	}
	return trimmed[:length], trimmed[length:]
}

// codeSpanLength is the length of the inline code that starts the text, or of its backticks when nothing closes them.
func codeSpanLength(text string) int {
	ticks := len(text) - len(strings.TrimLeft(text, "`"))
	if closing := strings.Index(text[ticks:], text[:ticks]); closing >= 0 {
		return ticks + closing + ticks
	}
	return ticks
}

// inExample is whether a page shows the text as code or keeps it in an HTML comment.
func (document *mentionDocument) inExample(position int) bool {
	if !document.examplesRead {
		document.examples, document.examplesRead = examplesOf(document.text), true
	}
	index, found := slices.BinarySearchFunc(document.examples, position, func(example textRange, position int) int {
		return example.start - position
	})
	if !found {
		index--
	}
	return index >= 0 && position < document.examples[index].end
}
