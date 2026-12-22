package lwconfig

import (
	"errors"
	"os/exec"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// gitRunner names this package's git queries in a check's record of what it read (internal/observed), so that
// internal/replay can ask git again and compare.
const gitRunner = "plan/lwconfig"

func init() {
	observed.RegisterRunner(gitRunner, func(directory string, args []string, _ string) observed.Answer {
		return gitAnswer(spawnGit(directory, args...))
	})
}

// runGit is spawnGit, recording the answer.
func runGit(directory string, args ...string) (gitResult, error) {
	observed.Asking(gitRunner, directory, args, "")
	result, err := spawnGit(directory, args...)
	observed.Asked(gitRunner, directory, args, "", gitAnswer(result, err))
	return result, err
}

func gitAnswer(result gitResult, err error) observed.Answer {
	if err == nil {
		return observed.Answer{Status: result.status, Stdout: result.stdout, Stderr: result.stderr}
	}
	answer := observed.Answer{Status: -1, Stderr: err.Error()}
	// spawnGit reports a start failure as a plain message; only a missing git is a state that repeats.
	var failure *Error
	if !errors.As(err, &failure) || !isMissingProgram(failure.Message) {
		answer.Failure = err.Error()
	}
	return answer
}

func isMissingProgram(message string) bool {
	missing := &exec.Error{Name: "git", Err: exec.ErrNotFound}
	return message == missing.Error()
}
