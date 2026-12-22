// Port of lib/shared/config-root-files.ts.
package sharedcoreunit

import (
	"fmt"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// escapeLineBreak: the note is one line, so a break in either path is shown as an escape; `terminalSafe` alone keeps
// the breaks that multiline output needs.
func escapeLineBreak(lineBreak rune) string {
	if lineBreak == '\r' {
		return "\\r"
	}
	if lineBreak == '\n' {
		return "\\n"
	}
	return "\\u" + jskit.PadStart(fmt.Sprintf("%x", lineBreak), 4, "0")
}

// escapeLineBreaks is `note.replaceAll(lineBreaks, escapeLineBreak)` for /[\r\n\u{85}\u{2028}\u{2029}]/gu.
func escapeLineBreaks(note string) string {
	var escaped strings.Builder
	for _, character := range note {
		switch character {
		case '\r', '\n', 0x85, 0x2028, 0x2029:
			escaped.WriteString(escapeLineBreak(character))
		default:
			escaped.WriteRune(character)
		}
	}
	return escaped.String()
}

// ExistingRootFiles keeps the config's `files` entries that exist. A `files` entry that does not exist leaves the
// program without it, as a missing package base leaves its settings out; `noted` keeps the note to one per missing
// file. Both engines load this, so it imports no compiler.
func ExistingRootFiles(config string, fileNames []string, fileExists func(filename string) bool, noted *jskit.Set[string]) []string {
	existing := []string{}
	for _, filename := range fileNames {
		if fileExists(filename) {
			existing = append(existing, filename)
			continue
		}
		if !noted.Has(filename) {
			noted.Add(filename)
			note := "Note: " + filename + ", listed in the \"files\" of " + nodeResolve(config) + ", does not exist; checked the project without it."
			observed.Stderr(system.TerminalSafe(escapeLineBreaks(note)))
		}
	}
	return existing
}
