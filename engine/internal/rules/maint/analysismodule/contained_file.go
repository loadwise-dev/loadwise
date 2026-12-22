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

// faultOf is what a panic on one file says about Loadwise. A file the scan could not read and a setting the project got
// wrong are not faults of Loadwise, so they still end the scan.
func faultOf(failure any, stack string) *model.FailedSource {
	switch failure.(type) {
	case UnreadableSource, maintinputs.ConfigError:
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

// fileDefects names the files a fault of Loadwise left out.
type fileDefects struct {
	host         ScanHost
	skippedFiles *[]model.SkippedFile
	stacks       []string
}

func (defects *fileDefects) record(file string, failed *model.FailedSource) {
	first, _, _ := strings.Cut(failed.Failure, "\n")
	reason := "Internal error: " + system.TerminalSafe(first)
	*defects.skippedFiles = append(*defects.skippedFiles, model.SkippedFile{File: file, Reason: reason})
	defects.host.NoteOnce("maintainability-internal-error:"+file, system.TerminalSafe("Note: "+file+": "+reason+". Skipped it."))
	defects.stacks = append(defects.stacks, file+": "+failed.Failure+"\n"+failed.Stack)
}
