package main

import (
	"os"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
)

// commandResult is what a standalone command prints, and its exit code.
type commandResult struct {
	Stdout string
	Stderr string
	Code   int
	// Threw marks a failure bin/loadwise.ts catches, after which it asks for no agent review.
	Threw bool
}

// endCommand prints the result of `loadwise <name...> <args>` and exits, adding the agent review prompt the Node CLI
// adds after a command that ran.
func endCommand(name []string, args []string, result commandResult) {
	os.Stdout.WriteString(result.Stdout)
	os.Stderr.WriteString(result.Stderr)
	if !result.Threw {
		if prompt := checkrun.ReviewPrompt(append(name, args...)); prompt != "" {
			os.Stderr.WriteString(prompt + "\n")
		}
	}
	os.Exit(result.Code)
}

func workingDirectory() string {
	cwd, err := os.Getwd()
	if err != nil {
		fail(err)
	}
	return cwd
}
