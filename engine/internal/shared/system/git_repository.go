package system

import (
	"errors"
	"strconv"
	"strings"
)

// RepositoryTop is the top folder of the repository around directory, for a run that `--changed-since` limits. Its
// error repeats what git said, unless git only found no repository there: a repository git refuses to read, for
// example because another user owns it, is no missing repository.
func RepositoryTop(directory string, maxBuffer int) (string, error) {
	result := RunGit(directory, []string{"rev-parse", "--show-toplevel"}, GitRunOptions{UseCwd: true, MaxBuffer: &maxBuffer})
	if result.OK {
		return strings.TrimSpace(result.Stdout), nil
	}
	message := "--changed-since needs a git repository, and git must be on PATH."
	if reason := repositoryFailure(result); reason != "" {
		message = "--changed-since could not read the git repository: " + reason
	}
	return "", errors.New(message)
}

func repositoryFailure(result GitResult) string {
	reason := strings.TrimSpace(result.Stderr)
	switch {
	case result.NotFound || strings.Contains(reason, "not a git repository"):
		return ""
	case reason != "":
		return reason
	case result.Error != nil:
		return result.Error.Error()
	case result.Status != nil:
		return "git stopped with exit code " + strconv.Itoa(*result.Status)
	}
	return "git was stopped"
}
