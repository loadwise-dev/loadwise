package system

import (
	"errors"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

var (
	// trustCommand is what Git advises when another user owns the repository, whatever language it speaks.
	trustCommand = regexp.MustCompile(`git config --global --add safe\.directory .+`)
	// unreadableRepository is Git's reason when files of the repository itself are damaged or closed to the user.
	unreadableRepository = regexp.MustCompile(`(?m)^(?:fatal|error): (.*(?:\bindex file (?:corrupt|smaller than expected|open failed)|` +
		`bad signature 0x|bad config (?:line|file)|unknown repository extension|Expected git repo version|Permission denied).*)`)
)

// RepositoryRefusal is the error to show when Git, which said detail, would not read a repository for a reason its
// user has to settle; nil for any other failure.
func RepositoryRefusal(detail string) error {
	if command := strings.TrimSpace(trustCommand.FindString(detail)); command != "" {
		return errors.New("Git refuses to read this repository because another user owns it. If you trust it, run `" +
			command + "`, then run Loadwise again.")
	}
	if match := unreadableRepository.FindStringSubmatch(detail); match != nil {
		return errors.New("Git cannot read this repository: " + strings.TrimRight(match[1], " \r.") +
			". Run `git status` in it, fix what Git reports, then run Loadwise again.")
	}
	return nil
}

// refused is result with the refusal as its error, so every reader of it says the same.
func refused(result GitResult) GitResult {
	if result.Status == nil || *result.Status != gitFatalStatus {
		return result
	}
	if refusal := RepositoryRefusal(result.Stderr); refusal != nil {
		return GitResult{Status: result.Status, Error: refusal}
	}
	return result
}
