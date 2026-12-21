package text

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// TerminalSafe is terminalSafe. Most lines are printable ASCII and need no copy.
func TerminalSafe(text string) string {
	if !needsReplacement(text) {
		return text
	}
	return system.TerminalSafe(text)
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
