// Port of lib/security/files/server-template-text.ts.
package filesci

import (
	"unicode/utf8"

	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

// Text scanning shared by the server-template raw output readers. Every helper reads forward only, so a
// malformed template stays linear: a missing closer ends the scan instead of rescanning the rest of the file.
//
// Offsets are UTF-8 byte offsets here; checkServerTemplateMarkup converts them to the UTF-16 columns the TS reports.

// TemplateComment is TemplateComment: called with the start and end of a comment.
type TemplateComment func(pos int, end int)

// IncompleteTemplate is IncompleteTemplate: called with the offset of a tag that never closes.
type IncompleteTemplate func(offset int)

// RawOutput is RawOutput.
type RawOutput struct {
	Offset     int
	Expression string
}

type delimitedRange struct {
	offset int
	body   string
	end    int
}

// textMatcher finds the first match of a pattern at or after `from`: its index and length, or found false. The
// delimiters of the TS are regular expressions; each one used is a literal or a literal with one optional lead
// character, which these find without converting the whole text for every call.
type textMatcher func(text string, from int) (index int, length int, found bool)

func literalMatcher(literal string) textMatcher {
	return func(text string, from int) (int, int, bool) {
		if from > len(text) {
			return 0, 0, false
		}
		found := strings.Index(text[from:], literal)
		if found == -1 {
			return 0, 0, false
		}
		return from + found, len(literal), true
	}
}

// optionalLeadMatcher is `/[-_]?<literal>/g`: the leftmost match starts one character early when that character is
// `-` or `_` and still inside the searched text.
func optionalLeadMatcher(literal string) textMatcher {
	find := literalMatcher(literal)
	return func(text string, from int) (int, int, bool) {
		index, length, found := find(text, from)
		if found && index > from && (text[index-1] == '-' || text[index-1] == '_') {
			return index - 1, length + 1, true
		}
		return index, length, found
	}
}

// Finds each opener and the first closer after it in one forward pass. Lazy `[\s\S]*?` regexes rescan
// the rest of the file for every unclosed opener, which is quadratic on malformed templates; here a
// missing closer ends the scan, since no later opener of the same kind can be closed either.
func delimited(text string, opener textMatcher, closer textMatcher) []delimitedRange {
	found := []delimitedRange{}
	position := 0
	for {
		openIndex, openLength, opened := opener(text, position)
		if !opened {
			return found
		}
		bodyStart := openIndex + openLength
		closeIndex, closeLength, closed := closer(text, bodyStart)
		if !closed {
			return found
		}
		end := closeIndex + closeLength
		found = append(found, delimitedRange{offset: openIndex, body: text[bodyStart:closeIndex], end: end})
		position = end
	}
}

// Replaces comments and literal blocks with spaces so offsets and line numbers stay the same. A byte becomes a byte:
// the offsets of the readers are byte offsets.
func blank(text string, opener textMatcher, closer textMatcher) string {
	var visible strings.Builder
	copied := 0
	for _, found := range delimited(text, opener, closer) {
		visible.WriteString(text[copied:found.offset])
		for index := found.offset; index < found.end; index++ {
			if text[index] == '\n' {
				visible.WriteByte('\n')
			} else {
				visible.WriteByte(' ')
			}
		}
		copied = found.end
	}
	visible.WriteString(text[copied:])
	return visible.String()
}

// The index of the quote that closes the string opened at `start`, or -1 when it never closes.
func closingQuote(text string, start int) int {
	for index := start + 1; index < len(text); index++ {
		if text[index] == '\\' {
			index++
		} else if text[index] == text[start] {
			return index
		}
	}
	return -1
}

// The index of the first `closer` at or after `start` outside quoted strings, or -1 when there is none
// or a string never closes (the engine rejects both).
func unquotedIndexOf(text string, closer string, start int, quotes string) int {
	index := start
	for index < len(text) {
		if strings.HasPrefix(text[index:], closer) {
			return index
		}
		if strings.IndexByte(quotes, text[index]) >= 0 {
			index = closingQuote(text, index)
		}
		if index < 0 {
			return -1
		}
		index++
	}
	return -1
}

// defaultQuotes is the TS default of the `quotes` parameter.
const defaultQuotes = `'"`

var quotedStringLiteral = jsre.MustCompile(`'(?:[^'\\]|\\.)*'|"(?:[^"\\]|\\.)*"`, "g")

// String literals are blanked so a `|` inside quotes is not read as a filter.
func withoutStrings(expression string) string {
	return quotedStringLiteral.ReplaceClosable(expression, func(literal *jsre.Match) string {
		return strings.Repeat(" ", len(literal.Groups[0]))
	}, jsre.EscapedQuote('\'', '@', true), jsre.EscapedQuote('"', '@', true))
}

// firstRune decodes the first character of the text.
func firstRune(text string) (rune, int) {
	return utf8.DecodeRuneInString(text)
}
