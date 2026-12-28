package checkrun

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
)

// abortedCheck is an error Node throws after its checkers ran: it prints no report, only what it had printed by then
// and the error, and exits with the code for invalid input.
type abortedCheck struct{ stdout, stderr string }

func (aborted *abortedCheck) Error() string { return aborted.stderr }

// abortedResult is a check that threw before printing its report: a text report has printed its scope by then, and
// check's own notes are out.
func (c *Context) abortedResult(runs []*text.ChildRun, aborted *abortedCheck) (*Result, error) {
	check := c.Plan.Check
	var notes strings.Builder
	writeNotes(&notes, c.Plan.Notes, runs)
	result := &Result{Code: invalidInputCode, Stderr: notes.String() + aborted.stderr}
	if check.Format != "text" {
		return result, nil
	}
	options, err := c.textOptions(check, checkers(check.Selected))
	if err != nil {
		return nil, err
	}
	result.Stdout = text.ScanScope(options, "")
	return result, nil
}
