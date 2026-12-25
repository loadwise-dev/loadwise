package system

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"sync"
	"time"
)

// ErrGitTimeout is in the error of a git run that a time limit ended. Such a run says nothing about the repository:
// what was asked for may well exist.
var ErrGitTimeout = errors.New("Git timed out")

// ErrGitOutputLimit is the error of a git run whose output was larger than its caller accepts.
var ErrGitOutputLimit = errors.New("git output exceeded maxBuffer")

// gitTimeouts holds the timeouts of the current check. Many callers read a failed query as "git knows nothing of
// this", so the check itself asks whether a time limit was behind one.
var gitTimeouts struct {
	sync.Mutex
	messages []string
}

func noteGitTimeout(err error) {
	if !errors.Is(err, ErrGitTimeout) {
		return
	}
	gitTimeouts.Lock()
	defer gitTimeouts.Unlock()
	if message := err.Error(); !slices.Contains(gitTimeouts.messages, message) {
		gitTimeouts.messages = append(gitTimeouts.messages, message)
	}
}

// TakeGitTimeouts returns what the git runs that a time limit ended since the last call said, each message once.
func TakeGitTimeouts() []string {
	gitTimeouts.Lock()
	defer gitTimeouts.Unlock()
	messages := gitTimeouts.messages
	gitTimeouts.messages = nil
	return messages
}

// unfinishedGitError names the time limit behind the error of a git run that did not finish, if there was one.
func unfinishedGitError(ctx context.Context, err error, limit time.Duration) error {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("%w: it gave no answer within %v.", ErrGitTimeout, limit)
	case errors.Is(err, exec.ErrWaitDelay):
		return fmt.Errorf("%w: it ended, but its output was still open %v later.", ErrGitTimeout, gitPipeGrace)
	case ctx.Err() != nil:
		return ctx.Err()
	}
	return err
}
