package jsre

import (
	"bytes"
	"strings"
)

// A pattern such as `\/\*[\s\S]*?\*\/` reads to the end of the text from every opener that nothing closes, which is
// quadratic on a text full of them. Closable overwrites, byte for byte, the openers that no closer can follow, so
// match the result and slice the original with the match's offsets. The caller picks as `by` an ASCII character its
// pattern treats like the one overwritten everywhere else.

// ReplaceClosable is Replace for a g pattern on a text whose unclosable openers the rules overwrite. The replacer
// gets the whole match as the text has it; other groups must not be able to hold an overwritten character.
func (r *Regexp) ReplaceClosable(text string, replacer func(match *Match) string, rules ...Closable) string {
	var result strings.Builder
	position := 0
	for _, match := range r.All(Unclosable(text, rules...)) {
		result.WriteString(text[position:match.Index])
		match.Groups[0] = text[match.Index:match.End()]
		result.WriteString(replacer(match))
		position = match.End()
	}
	result.WriteString(text[position:])
	return result.String()
}

// Closable tells how to find the openers that cannot close.
type Closable func(text []byte)

// Unclosable applies each rule to a copy of the text.
func Unclosable(text string, rules ...Closable) string {
	buffer := []byte(text)
	for _, rule := range rules {
		rule(buffer)
	}
	return string(buffer)
}

// Opener overwrites every `opener` after the last `closer`.
func Opener(opener byte, closer byte, by byte) Closable {
	return func(text []byte) {
		for index := bytes.LastIndexByte(text, closer) + 1; index < len(text); index++ {
			if text[index] == opener {
				text[index] = by
			}
		}
	}
}

// BlockComment overwrites the `*` of every `/*` after the last `*/`.
func BlockComment(by byte) Closable {
	return func(text []byte) {
		// The `/` of the last closer cannot start a comment that closes; a text without a closer starts at 0.
		from := max(0, bytes.LastIndex(text, []byte("*/"))+1)
		for index := from; index+1 < len(text); index++ {
			if text[index] == '/' && text[index+1] == '*' {
				text[index+1] = by
			}
		}
	}
}

// EscapedQuote is for `q(?:\\x|[^q\\])*q`, where a backslash takes the next character with it: it overwrites the quotes
// that no unescaped quote follows. With `dotOnly` the pattern spells the escape `\\.`, which cannot take a line
// terminator, so such a backslash also ends what an opener before it can reach.
func EscapedQuote(quote byte, by byte, dotOnly bool) Closable {
	return func(text []byte) {
		// Read right to left: `closable` says whether an unescaped quote lies ahead within reach.
		closable := false
		for index := len(text) - 1; index >= 0; index-- {
			switch {
			case text[index] == quote:
				escaped := backslashesBefore(text, index)%2 == 1
				opensNothing := !closable
				closable = closable || !escaped
				if opensNothing && escaped {
					text[index] = by
				}
			case dotOnly && text[index] == '\\' && startsLineTerminator(text[index+1:]) && backslashesBefore(text, index)%2 == 0:
				closable = false
			}
		}
	}
}

// EscapedStringPrefix is for `[Ee]'(?:\\x|[^'\\])*'`: it overwrites the E of each `E'` that no unescaped quote follows,
// leaving the quote to the pattern's other alternatives.
func EscapedStringPrefix(by byte) Closable {
	return func(text []byte) {
		closable := false
		for index := len(text) - 1; index > 0; index-- {
			if text[index] != '\'' {
				continue
			}
			if !closable && (text[index-1] == 'E' || text[index-1] == 'e') {
				text[index-1] = by
			}
			closable = closable || backslashesBefore(text, index)%2 == 0
		}
	}
}

func backslashesBefore(text []byte, index int) int {
	count := 0
	for index > count && text[index-count-1] == '\\' {
		count++
	}
	return count
}

func startsLineTerminator(text []byte) bool {
	if len(text) == 0 {
		return false
	}
	rest := string(text[:min(3, len(text))])
	return rest[0] == '\n' || rest[0] == '\r' || rest == "\u2028" || rest == "\u2029"
}
