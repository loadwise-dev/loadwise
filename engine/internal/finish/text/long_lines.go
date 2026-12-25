package text

import "unicode/utf8"

const (
	// maxSourceLine is how many bytes of a source line a text report prints. A generated file can hold megabytes in one
	// line; the JSON report has it whole.
	maxSourceLine = 240
	// sourceLineLead is how much of a cut line is shown before the change.
	sourceLineLead = 80
	cutMark        = "..."
)

// cutSourceLine is the part of a long line around the byte at, with a mark where text was left out.
func cutSourceLine(line string, at int) string {
	if len(line) <= maxSourceLine {
		return line
	}
	start := min(max(at-sourceLineLead, 0), len(line)-maxSourceLine)
	end := start + maxSourceLine
	for start < end && !utf8.RuneStart(line[start]) {
		start++
	}
	for end > start && end < len(line) && !utf8.RuneStart(line[end]) {
		end--
	}
	shown := line[start:end]
	if start > 0 {
		shown = cutMark + shown
	}
	if end < len(line) {
		shown += cutMark
	}
	return shown
}

// changeStart is the byte at which line starts to differ from the line in the same place of the other side; 0 when
// there is none.
func changeStart(line string, others []string, index int) int {
	if len(line) <= maxSourceLine || index >= len(others) {
		return 0
	}
	other := others[index]
	at := 0
	for at < len(line) && at < len(other) && line[at] == other[at] {
		at++
	}
	return at
}
