package system

import (
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// gitRunner names RunGit's queries in a check's record of what it read (internal/observed), so that internal/replay
// can ask git again and compare.
const gitRunner = "shared/system"

func init() {
	observed.RegisterRunner(gitRunner, func(directory string, args []string, encoded string) observed.Answer {
		options, ok := decodeGitOptions(encoded)
		if !ok {
			return observed.Answer{Failure: "unknown options"}
		}
		// A replay asks outside any scan, where the git service is off.
		defer scanservice.EnableGit()()
		return gitAnswer(runGit(directory, args, options))
	})
}

// RunGit is runGit, recording the answer. A query that reads its standard input is not one a record can repeat.
func RunGit(directory string, args []string, options ...GitRunOptions) GitResult {
	var settings GitRunOptions
	if len(options) > 0 {
		settings = options[0]
	}
	return RunGitNarrowed(directory, args, settings, func(ask func(args []string) GitResult) GitResult { return ask(args) })
}

// RunGitNarrowed is RunGit for a question that answer settles with less work than git would need for args, from its
// own reads and at most a narrower question to git (ask). The record holds args, whose inputs include those of the
// narrower question.
func RunGitNarrowed(directory string, args []string, settings GitRunOptions, answer func(ask func(args []string) GitResult) GitResult) GitResult {
	if settings.Input == nil && observed.Active() {
		observed.Asking(gitRunner, directory, args, encodeGitOptions(settings))
	}
	result := answer(func(narrower []string) GitResult {
		asked := runGit(directory, narrower, settings)
		noteGitTimeout(asked.Error)
		return asked
	})
	if settings.Input != nil {
		observed.Taint("git read its standard input")
		return result
	}
	observed.Asked(gitRunner, directory, args, encodeGitOptions(settings), gitAnswer(result))
	return result
}

func gitAnswer(result GitResult) observed.Answer {
	answer := observed.Answer{Status: -1, Stdout: result.Stdout, Stderr: result.Stderr}
	if result.Status != nil {
		answer.Status = *result.Status
	}
	if result.Error != nil && !result.NotFound {
		answer.Failure = result.Error.Error()
	}
	return answer
}

// encodeGitOptions is the options as "<timeout ms>,<max buffer>,<use cwd>", 0 for an unset number.
func encodeGitOptions(options GitRunOptions) string {
	number := func(value *int) string {
		if value == nil {
			return "0"
		}
		return strconv.Itoa(*value)
	}
	return number(options.TimeoutMs) + "," + number(options.MaxBuffer) + "," + strconv.FormatBool(options.UseCwd)
}

func decodeGitOptions(encoded string) (GitRunOptions, bool) {
	parts := strings.Split(encoded, ",")
	if len(parts) != 3 {
		return GitRunOptions{}, false
	}
	timeout, timeoutErr := strconv.Atoi(parts[0])
	buffer, bufferErr := strconv.Atoi(parts[1])
	useCwd, cwdErr := strconv.ParseBool(parts[2])
	if timeoutErr != nil || bufferErr != nil || cwdErr != nil {
		return GitRunOptions{}, false
	}
	options := GitRunOptions{UseCwd: useCwd}
	if timeout != 0 {
		options.TimeoutMs = &timeout
	}
	if buffer != 0 {
		options.MaxBuffer = &buffer
	}
	return options, true
}
