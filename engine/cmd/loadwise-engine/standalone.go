package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

// commandResult is what a standalone command prints, and its exit code.
type commandResult struct {
	Stdout string
	Stderr string
	Code   int
	// Threw marks a failure bin/loadwise.ts catches, after which it asks for no agent review.
	Threw bool
}

// runWhole prints the result of a command the engine runs whole. A panic of it ends the command alone, as an
// unexpected failure.
func runWhole(name, args []string, command func() commandResult) {
	defer func() {
		if panicked := recover(); panicked != nil {
			plan.DebugDetails(os.Getenv)
			failUnexpectedly(fmt.Errorf("%v", panicked), append(name, args...))
		}
	}()
	result := command()
	// A run that opted in to crash reports has the launcher send one, in place of the hint about asking.
	if result.Threw && checkrun.ReportsCrashes(args, os.Getenv) {
		if stderr, hinted := strings.CutSuffix(result.Stderr, checkrun.UnexpectedErrorNote+"\n"); hinted {
			result.Stderr = stderr
			checkrun.LauncherRequest{CrashReport: true}.Send(os.Getenv)
		}
	}
	endCommand(name, args, result)
}

// standaloneFailure words a thrown error as dispatch and bin/loadwise.ts print it.
func standaloneFailure(err error) commandResult {
	failure, isConfigError := errors.AsType[*lwconfig.Error](err)
	if !isConfigError {
		failure = &lwconfig.Error{Message: err.Error()}
	}
	return commandResult{Stderr: failure.Stderr(), Code: lwconfig.InvalidInputCode, Threw: true}
}

// endCommand prints the result of `loadwise <name...> <args>` and exits, adding the agent review prompt the Node CLI
// adds after a command that ran.
func endCommand(name []string, args []string, result commandResult) {
	writeReport(result.Stdout)
	writeStderr(result.Stderr)
	if !result.Threw {
		if prompt := checkrun.ReviewPrompt(append(name, args...)); prompt != "" {
			writeStderr(prompt + "\n")
		}
	}
	os.Exit(result.Code)
}

func writeReport(text string) {
	if _, err := os.Stdout.WriteString(text); err != nil {
		writeStderr("Loadwise could not write its report: " + err.Error() + "\n")
		os.Exit(usageExitCode)
	}
}

func workingDirectory() string {
	cwd, err := currentDirectory()
	if err != nil {
		fail(err)
	}
	return cwd
}
