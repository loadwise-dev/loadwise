package checkrun

// A fault of Loadwise is contained to the smallest part it broke: the rest of the run is reported, what was not
// checked is named and the run exits with 2. Nothing is remembered or written as a baseline from it.

import (
	"errors"
	"fmt"

	"github.com/loadwise-dev/loadwise/engine/internal/plan"
)

// debugNote follows a failure of Loadwise itself.
const debugNote = "Run again with LOADWISE_CHECK_DEBUG=1 to see details, and report it at " +
	"https://github.com/loadwise-dev/loadwise/issues."

// checkerFailure is a fault of Loadwise in one checker.
type checkerFailure struct{ pillar, message string }

func (failure *checkerFailure) Error() string {
	return fmt.Sprintf("The %s checker failed: %s", checkerNames[failure.pillar], failure.message)
}

// internalFailure is a state no input can reach. It ends the part of the check as an unexpected failure of pillar,
// never as a report that silently lacks something.
func internalFailure(pillar, format string, arguments ...any) error {
	return &checkerFailure{pillar, fmt.Errorf(format, arguments...).Error()}
}

// guard runs run and turns a panic of it into its error.
func (c *Context) guard(run func() error) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			plan.DebugDetails(c.Getenv)
			err = fmt.Errorf("%v", recovered)
		}
	}()
	return run()
}

// contained records that a part of the run failed inside Loadwise while the rest is reported, and returns what to
// print about it. A run that opted in sends a crash report in place of the hint about asking for one.
func (c *Context) contained() string {
	c.defective.Store(true)
	if reportsCrashes(c.Options.Argv, c.Getenv) {
		c.crashed.Store(true)
		return debugNote + "\n"
	}
	return debugNote + "\n" + unexpectedErrorNote + "\n"
}

// endsTheCheck is true for an error that stops the whole check by design, not for a failure of one checker.
func endsTheCheck(err error) bool {
	var aborted *abortedCheck
	var planned *plan.Error
	return errors.As(err, &aborted) || errors.As(err, &planned)
}

// childFailureOf is how a child that ended with err failed.
func childFailureOf(err error) childFailure {
	var defect *checkerFailure
	if errors.As(err, &defect) {
		return childFailure{message: defect.message, internal: true}
	}
	return childFailure{message: err.Error()}
}
