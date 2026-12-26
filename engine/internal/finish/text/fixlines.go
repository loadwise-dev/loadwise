package text

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// DiffLines is diffLines: the changed lines of before and after with their unchanged context at either end, each
// marked and indented, the common indentation of the non-blank lines removed. A very long line is cut around its change.
func DiffLines(before, after string) []string {
	removed := strings.Split(before, "\n")
	added := strings.Split(after, "\n")
	prefix := 0
	for prefix < len(removed) && prefix < len(added) && removed[prefix] == added[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(removed)-prefix && suffix < len(added)-prefix &&
		removed[len(removed)-1-suffix] == added[len(added)-1-suffix] {
		suffix++
	}
	type row struct {
		marker, line string
		// change is where the line starts to differ from the other side.
		change int
	}
	rows := make([]row, 0, len(removed)+len(added)-prefix-suffix)
	for _, line := range removed[:prefix] {
		rows = append(rows, row{"  ", line, 0})
	}
	removedOnly, addedOnly := removed[prefix:len(removed)-suffix], added[prefix:len(added)-suffix]
	for index, line := range removedOnly {
		rows = append(rows, row{"- ", line, changeStart(line, addedOnly, index)})
	}
	for index, line := range addedOnly {
		rows = append(rows, row{"+ ", line, changeStart(line, removedOnly, index)})
	}
	for _, line := range removed[len(removed)-suffix:] {
		rows = append(rows, row{"  ", line, 0})
	}
	// Math.min() of no lines is Infinity, which slices every line to nothing.
	indentation, anyLine := 0, false
	for _, current := range rows {
		if jskit.Trim(current.line) == "" {
			continue
		}
		width := len(current.line) - len(strings.TrimLeft(current.line, " \t"))
		if !anyLine || width < indentation {
			indentation, anyLine = width, true
		}
	}
	lines := make([]string, len(rows))
	for index, current := range rows {
		shown := ""
		if anyLine {
			shown = cutSourceLine(jskit.SliceFrom(current.line, indentation), current.change-indentation)
		}
		lines[index] = "    " + current.marker + shown
	}
	return lines
}

// WrapWords is wrapWords: text broken at whitespace into lines of at most width UTF-16 units; a longer word keeps
// its own line.
func WrapWords(text string, width int) []string {
	var lines []string
	line, lineLength := "", 0
	for _, word := range strings.FieldsFunc(text, jskit.IsWhitespace) {
		wordLength := jskit.Length(word)
		switch {
		case line != "" && lineLength+1+wordLength > width:
			lines = append(lines, line)
			line, lineLength = word, wordLength
		case line != "":
			line += " " + word
			lineLength += 1 + wordLength
		default:
			line, lineLength = word, wordLength
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

const terminalNoteWidth = 100

// LabelledLines is labelledLines: a labelled note wrapped to the terminal note width, continuation lines aligned
// under the text after the label.
func LabelledLines(label, text, indentation string) []string {
	head := indentation + label + ": "
	headLength := jskit.Length(head)
	hanging := strings.Repeat(" ", headLength)
	wrapped := WrapWords(text, terminalNoteWidth-headLength)
	for index := range wrapped {
		if index == 0 {
			wrapped[index] = head + wrapped[index]
		} else {
			wrapped[index] = hanging + wrapped[index]
		}
	}
	return wrapped
}

// fixLines is the source checkers' fixLines: each change as a diff (a new file as added lines), then the note.
// createFiles is false for maintainability, whose fixes never create a file.
func fixLines(fix *jsv.Object, createFiles bool) []string {
	var lines []string
	changes, _ := field(fix, "changes").([]any)
	for _, item := range changes {
		change := objectOf(item)
		file := jsString(field(change, "file"))
		if createFiles && truthy(change, "create") {
			lines = append(lines, "  Fix ("+file+", new file):")
			for _, line := range strings.Split(jsString(field(change, "after")), "\n") {
				lines = append(lines, "    + "+cutSourceLine(line, 0))
			}
			continue
		}
		lines = append(lines, "  Fix ("+file+":"+jsString(field(change, "line"))+"):")
		lines = append(lines, DiffLines(jsString(field(change, "before")), jsString(field(change, "after")))...)
	}
	if note := field(fix, "note"); jsv.Truthy(note) {
		lines = append(lines, LabelledLines("Note", jsString(note), "  ")...)
	}
	return lines
}
