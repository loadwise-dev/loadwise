// Port of lib/shared/system/terminal-safe.ts.
package system

import (
	"strings"
	"unicode"
)

// Text output quotes scanned code: messages, file names and fix diffs. A control character in it, such as an escape
// sequence in a pull request's file, would be run by the terminal instead of shown, so text output prints a
// placeholder for each one. JSON, SARIF and saved reports keep the exact text.

const controlPlaceholder = '\uFFFD'

// isTerminalControl: every control character except a newline, a tab and the carriage return that ends a CRLF line,
// and the bidi controls, which can reorder displayed locations.
func isTerminalControl(character rune) bool {
	if character == '\n' || character == '\t' || character == '\r' {
		return false
	}
	return unicode.Is(unicode.Cc, character) || unicode.Is(unicode.Bidi_Control, character)
}

// TerminalSafe replaces each control character with U+FFFD. A carriage return inside a line would let the rest
// overwrite what precedes it, so one is kept only when it ends a CRLF line or the text (the regular expression's
// `\r(?!\n|$)`).
func TerminalSafe(text string) string {
	var safe strings.Builder
	safe.Grow(len(text))
	for index, character := range text {
		switch {
		case character == '\r':
			rest := text[index+1:]
			if rest == "" || rest[0] == '\n' {
				safe.WriteRune(character)
			} else {
				safe.WriteRune(controlPlaceholder)
			}
		case isTerminalControl(character):
			safe.WriteRune(controlPlaceholder)
		default:
			safe.WriteRune(character)
		}
	}
	return safe.String()
}

// TerminalPrinter wraps `print` so every line is made safe and then styled.
func TerminalPrinter(print func(line string)) func(line string) {
	return func(line string) { print(StyleTerminalLine(TerminalSafe(line))) }
}

// printTerminalLine (`console.log` of a styled line) is not ported: a Go engine process keeps stdout for its own
// protocol, so text output stays with Node.
