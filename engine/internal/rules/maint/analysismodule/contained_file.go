// A fault of Loadwise in one file leaves that file out, as a file that does not parse is left out; the rest of the scan
// is reported.
package analysismodule

import (
	"fmt"
	"runtime/debug"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// Configuration errors affect the project. Read failures only exclude that file.
func faultOf(failure any, stack string) *model.FailedSource {
	switch failure := failure.(type) {
	case UnreadableSource:
		// The source checkers word it the same way, so that a check notes the file once.
		reason := "Could not read source"
		if failure.Code != "" {
			reason += " (" + failure.Code + ")"
		}
		return &model.FailedSource{Failure: reason, Unreadable: true}
	case maintinputs.ConfigError:
		panic(failure)
	}
	return &model.FailedSource{Failure: fmt.Sprint(failure), Stack: stack}
}

// contain runs the work on one file and returns how it failed, nil when it did not.
func contain(work func()) (failed *model.FailedSource) {
	defer func() {
		if failure := recover(); failure != nil {
			failed = faultOf(failure, string(debug.Stack()))
		}
	}()
	work()
	return nil
}

// fileDefects tracks missing imports separately from internal errors.
type fileDefects struct {
	host         ScanHost
	skippedFiles *[]model.SkippedFile
	stacks       []string
	lostImports  bool
}

func (defects *fileDefects) record(file string, failed *model.FailedSource) {
	defects.lostImports = true
	if failed.Unreadable {
		*defects.skippedFiles = append(*defects.skippedFiles, model.SkippedFile{File: file, Reason: failed.Failure})
		defects.host.NoteOnce("maintainability-unreadable:"+file, system.TerminalSafe("Note: "+file+": "+failed.Failure+". Skipped it."))
		return
	}
	first, _, _ := strings.Cut(failed.Failure, "\n")
	reason := "Internal error: " + system.TerminalSafe(first)
	*defects.skippedFiles = append(*defects.skippedFiles, model.SkippedFile{File: file, Reason: reason})
	defects.host.NoteOnce("maintainability-internal-error:"+file, system.TerminalSafe("Note: "+file+": "+reason+". Skipped it."))
	defects.stacks = append(defects.stacks, file+": "+failed.Failure+"\n"+failed.Stack)
}
