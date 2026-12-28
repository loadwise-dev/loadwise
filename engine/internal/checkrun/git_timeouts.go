package checkrun

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// timedOutGitNotes are the notes about the git runs a time limit ended since the last call. A scan reads a query
// without an answer as "nothing there", so files or findings can be missing from it.
func timedOutGitNotes() []string {
	var notes []string
	for _, message := range system.TakeGitTimeouts() {
		notes = append(notes, text.TerminalSafe(message+" The scan is incomplete, so findings may be missing. Run it again."))
	}
	return notes
}

// failRunsOfTimedOutGit marks every checker's run incomplete after a git run timed out: the checkers share the file
// list and the changed lines, so none of them is known to have seen everything.
func (c *Context) failRunsOfTimedOutGit(runs []*text.ChildRun) {
	notes := timedOutGitNotes()
	if len(notes) == 0 {
		return
	}
	c.Plan.Notes = append(c.Plan.Notes, notes...)
	for _, run := range runs {
		if run != nil {
			run.Code = invalidInputCode
		}
	}
}
