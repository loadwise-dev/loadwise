package text

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const replacementCharacter = "\uFFFD"

// TerminalSafe is terminalSafe: every control character except a newline, a tab and the carriage return that ends a
// line (or the text) becomes U+FFFD, and so does every bidi control, so scanned code cannot drive the terminal.
func TerminalSafe(text string) string {
	if !needsReplacement(text) {
		return text
	}
	var out strings.Builder
	out.Grow(len(text) + 8)
	for index := 0; index < len(text); {
		character, size := utf8.DecodeRuneInString(text[index:])
		switch {
		case character == '\r':
			if next := index + 1; next == len(text) || text[next] == '\n' {
				out.WriteByte('\r')
			} else {
				out.WriteString(replacementCharacter)
			}
		case isUnsafe(character):
			out.WriteString(replacementCharacter)
		default:
			out.WriteString(text[index : index+size])
		}
		index += size
	}
	return out.String()
}

func needsReplacement(text string) bool {
	for index := 0; index < len(text); index++ {
		character := text[index]
		if character < 0x20 && character != '\n' && character != '\t' {
			return true
		}
		if character == 0x7F || character >= utf8.RuneSelf {
			return true
		}
	}
	return false
}

// isUnsafe reports a control character other than \n, \t and \r, or a bidi control.
func isUnsafe(character rune) bool {
	switch {
	case character == '\n' || character == '\t' || character == '\r':
		return false
	case character < 0x20 || (character >= 0x7F && character <= 0x9F):
		return true
	}
	return isBidiControl(character)
}

// isBidiControl is \p{Bidi_Control}.
func isBidiControl(character rune) bool {
	switch {
	case character == 0x061C, character == 0x200E, character == 0x200F:
		return true
	case character >= 0x202A && character <= 0x202E:
		return true
	case character >= 0x2066 && character <= 0x2069:
		return true
	}
	return false
}

// isControlOrFormat is [\p{Cc}\p{Cf}].
func isControlOrFormat(character rune) bool {
	return unicode.Is(unicode.Cc, character) || unicode.Is(unicode.Cf, character)
}

// sectionHeader is styleSectionHeader without color: `loadwise check` output is plain under NO_COLOR, when piped and
// in agent sessions.
func sectionHeader(title string) string { return "== " + title + " ==" }

// output collects printed lines as console.log writes them.
type output struct{ strings.Builder }

// line is console.log(text).
func (o *output) line(text string) {
	o.WriteString(text)
	o.WriteByte('\n')
}

// safe is terminalPrinter(print)(text): the line as text output prints scanned content.
func (o *output) safe(text string) { o.line(TerminalSafe(text)) }

// lines prints each line through print.
func (o *output) lines(lines []string, print func(string)) {
	for _, line := range lines {
		print(line)
	}
}
