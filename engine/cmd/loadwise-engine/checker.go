package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// runChecker runs `loadwise perf|rel|maint|sec|a11y <args>`, args starting with the checker, and exits with its
// status, or exits 3 without output when the Node CLI must run it.
func runChecker(args []string) {
	avoidPowerThrottling()
	tuneGC(checkEngines)
	cwd, err := os.Getwd()
	if err != nil {
		fail(err)
	}
	options := checkrun.Options{Cwd: cwd, Argv: args, PackageRoot: packageRoot(),
		StdoutTTY: system.IsTerminal(os.Stdout), StderrTTY: system.IsTerminal(os.Stderr)}
	result, err := recovered(checkrun.RunStandalone, options)
	var uncovered *checkrun.Unsupported
	switch {
	case errors.As(err, &uncovered):
		if os.Getenv("LOADWISE_CHECK_DEBUG") == "1" {
			fmt.Fprintln(os.Stderr, "loadwise-engine: "+err.Error())
		}
		os.Exit(unplannedExitCode)
	case err != nil:
		failUnexpectedly(err, options.Argv)
	}
	os.Stdout.WriteString(result.Stdout)
	os.Stderr.WriteString(result.Stderr)
	result.Launcher.Send(os.Getenv)
	os.Exit(result.Code)
}
