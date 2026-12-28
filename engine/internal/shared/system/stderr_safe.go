package system

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// Notes on stderr quote file names, settings and source text whatever the output format, so every byte written there
// is cleaned as text output is. A GitHub runner also reads workflow commands from stderr: a name with a line break in
// it must not start one.

func init() { observed.CleanStderr = StderrSafe }

// StderrSafe is TerminalSafe, with every GitHub workflow command broken. No note of Loadwise's own begins with "::" or
// holds "##[".
func StderrSafe(text string) string {
	return EscapeWorkflowCommands(TerminalSafe(text))
}

// EscapeWorkflowCommands also accepts formatted terminal output with trusted color sequences.
func EscapeWorkflowCommands(text string) string {
	if !strings.Contains(text, "::") && !strings.Contains(text, "##[") {
		return text
	}
	lines := strings.Split(text, "\n")
	for index, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "::") {
			line = string(controlPlaceholder) + line
		}
		lines[index] = strings.ReplaceAll(line, "##[", "##"+string(controlPlaceholder)+"[")
	}
	return strings.Join(lines, "\n")
}
