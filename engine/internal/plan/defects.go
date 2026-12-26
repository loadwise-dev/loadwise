package plan

// A part of a source scan that fails inside Loadwise, such as one program or one file, is left out and named; the rest
// of the scan is reported without it.

import (
	"os"
	"runtime/debug"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// DebugVariable asks for the details of a failure inside Loadwise.
const DebugVariable = "LOADWISE_CHECK_DEBUG"

// DebugDetails prints the stack of the calling goroutine, or else details, when the run asked for them. It is called
// while a panic is being recovered, whose frames are still on the stack.
func DebugDetails(getenv func(string) string, details ...string) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if getenv(DebugVariable) != "1" {
		return
	}
	if len(details) == 0 {
		details = []string{string(debug.Stack())}
	}
	observed.Stderr("loadwise-engine: " + strings.Join(details, "\n"))
}

// internalReason is the reason a report gives for what a failure inside Loadwise left out.
func internalReason(message string) string {
	first, _, _ := strings.Cut(message, "\n")
	return "Internal error: " + system.TerminalSafe(first)
}

// defect records that message ended part of the scan.
func (run *sourceRun) defect(message string) {
	run.result.Defects = append(run.result.Defects, message)
}

// defectEntry is the skipped-file entry and note of what a failure left out.
func (run *sourceRun) defectEntry(file, message string) (model.SkippedFile, string) {
	run.defect(message)
	entry := model.SkippedFile{File: file, Reason: internalReason(message)}
	return entry, system.TerminalSafe("Note: " + file + ": " + entry.Reason + ". Skipped it.")
}
