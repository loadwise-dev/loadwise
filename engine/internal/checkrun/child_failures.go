package checkrun

// A checker that fails prints no report: its child exits with the message, as bin/loadwise.ts prints a thrown error.

import (
	"fmt"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

// failureLines is what a checker process prints for an error it throws (the catch of bin/loadwise.ts).
func failureLines(message string) string {
	lines := text.TerminalSafe(message) + "\n"
	if !isExpectedCheckerError(message) {
		lines += unexpectedErrorNote + "\n"
	}
	return lines
}

// childFailure is what ended one child.
type childFailure struct {
	message string
	// internal is a failure of Loadwise itself, whose message names the checker.
	internal bool
}

// describe is the failure's message for the checkers of a child. A mistake of the user is no failure of a checker.
func (failure childFailure) describe(commands []string) string {
	if !failure.internal || lwconfig.IsUserMistake(failure.message) {
		return failure.message
	}
	names := make([]string, len(commands))
	for index, command := range commands {
		names[index] = checkerNames[command]
	}
	label := "checker"
	if len(names) > 1 {
		label = "checkers"
		names = []string{strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]}
	}
	return fmt.Sprintf("The %s %s failed: %s", names[0], label, failure.message)
}

var checkerNames = map[string]string{
	"perf": "performance", "rel": "reliability", "maint": "maintainability", "sec": "security", "a11y": "accessibility",
}

// failedChild is the runs of a child that failed: every checker exits 2, and the first carries the child's stderr,
// which runSharedSourceCheck of pillars.ts keeps once.
func (c *Context) failedChild(commands []string, notes []string, failure childFailure) (map[string]*text.ChildRun, error) {
	message := failure.describe(commands)
	defect := failure.internal && !isExpectedCheckerError(message)
	if defect {
		c.defective.Store(true)
	}
	// Node reports an unexpected error when asked to, in place of the hint about asking.
	reported := !isExpectedCheckerError(message) && reportsCrashes(c.Options.Argv, c.Getenv)
	if reported {
		c.crashed.Store(true)
	}
	if lwconfig.IsUserMistake(message) {
		// A note that a part of the scan stopped for this reason would only say it twice.
		notes = slices.DeleteFunc(slices.Clone(notes), func(note string) bool { return strings.Contains(note, message) })
	}
	runs := map[string]*text.ChildRun{}
	for index, command := range commands {
		runs[command] = &text.ChildRun{Code: invalidInputExitCode}
		if index == 0 {
			runs[command] = failedRun(notes, message)
			hint := unexpectedErrorNote + "\n"
			stderr, hinted := strings.CutSuffix(runs[command].Stderr, hint)
			if defect {
				stderr += debugNote + "\n"
			}
			if hinted && !reported {
				stderr += hint
			}
			runs[command].Stderr = stderr
		}
	}
	return runs, nil
}

// childCommands are the checkers of a child, the one it runs as first.
func childCommands(child *plan.Child) []string {
	commands := []string{child.Argv[0]}
	for _, pillar := range child.Pillars {
		if pillar != child.Argv[0] {
			commands = append(commands, pillar)
		}
	}
	return commands
}
