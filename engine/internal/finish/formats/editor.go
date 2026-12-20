package formats

import (
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// The task matcher of the editor integration reads these lines; EditorProblemPattern captures the path last so spaces
// and separators in it cannot shift the other fields.
const (
	EditorScanStart        = "Loadwise scan started"
	EditorScanEnd          = "Loadwise scan finished"
	EditorScanReady        = "Loadwise watch ready"
	EditorScanBeginPattern = `^(?:` + EditorScanStart + `|` + EditorScanReady + ` (.+))$`
	EditorProblemPattern   = `^loadwise \| (\d+) \| (\d+) \| (error|warning|info) \| (.+?) \| (.*?) \| ([\s\S]+)$`
	editorSeparator        = " | "
)

// isBidiControl is \p{Bidi_Control}.
func isBidiControl(character rune) bool {
	return character == 0x061C || character == 0x200E || character == 0x200F ||
		character >= 0x202A && character <= 0x202E || character >= 0x2066 && character <= 0x2069
}

// terminalSafe replaces each control character a terminal would act on with U+FFFD: every C0/C1 control except a
// newline, a tab and the carriage return that ends a CRLF line or the text, and the bidi controls.
func terminalSafe(text string) string {
	var out strings.Builder
	out.Grow(len(text))
	for index, character := range text {
		switch {
		case character == '\r':
			if next := index + 1; next == len(text) || text[next] == '\n' {
				out.WriteByte('\r')
			} else {
				out.WriteRune('\uFFFD')
			}
		case character == '\n' || character == '\t':
			out.WriteRune(character)
		case character < 0x20 || character >= 0x7F && character <= 0x9F || isBidiControl(character):
			out.WriteRune('\uFFFD')
		default:
			if character == utf8.RuneError {
				out.WriteRune('\uFFFD')
			} else {
				out.WriteRune(character)
			}
		}
	}
	return out.String()
}

// singleLine is terminalSafe text on one line.
func singleLine(text string) string {
	return strings.NewReplacer("\r", " ", "\n", " ", "\t", " ", "\u2028", " ", "\u2029", " ").Replace(terminalSafe(text))
}

// matcherField puts a thin space where a field's " |" would otherwise form a separator with the next character.
func matcherField(value string) string {
	var out strings.Builder
	for index := 0; index <= len(value); index++ {
		afterPipe := index >= 2 && value[index-2] == ' ' && value[index-1] == '|'
		if index == len(value) {
			if afterPipe {
				out.WriteRune('\u2009')
			}
			break
		}
		if afterPipe && value[index] == ' ' {
			out.WriteRune('\u2009')
			continue
		}
		out.WriteByte(value[index])
	}
	return out.String()
}

func (r *renderer) formatEditor(entries []Entry) string {
	var lines []string
	for _, entry := range entries {
		for _, finding := range entry.findings() {
			message := singleLine(jsString(finding.Get("message")))
			ruleID := singleLine(jsString(finding.Get("ruleId")))
			fileValue := finding.Get("file")
			if !jsv.Truthy(fileValue) {
				lines = append(lines, "Loadwise ("+ruleID+"): "+message)
				continue
			}
			name, ok := fileValue.(string)
			if !ok {
				throw(errors.New(`TypeError [ERR_INVALID_ARG_TYPE]: The "paths[1]" argument must be of type string`))
			}
			file := r.path.resolve(entry.Root, name)
			line := jskit.NumberToString(positivePosition(finding.Get("line")))
			if singleLine(file) != file || file != jskit.TrimEnd(file) || r.path.sep() == "/" && strings.Contains(file, `\`) {
				lines = append(lines, "Loadwise cannot link "+singleLine(jsv.Quote(file))+":"+line+" ("+ruleID+"): "+message)
				continue
			}
			level := r.findingLevel(entry.Pillar, finding)
			if level == "note" {
				level = "info"
			}
			lines = append(lines, strings.Join([]string{
				"loadwise",
				line,
				jskit.NumberToString(positivePosition(finding.Get("column"))),
				level,
				matcherField(ruleID),
				matcherField(message),
				file,
			}, editorSeparator))
		}
	}
	return strings.Join(lines, "\n")
}
