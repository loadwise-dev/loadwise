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
	result, err := checkrun.RunStandalone(checkrun.Options{Cwd: cwd, Argv: args, PackageRoot: packageRoot(),
		StdoutTTY: system.IsTerminal(os.Stdout), StderrTTY: system.IsTerminal(os.Stderr)})
	if err != nil {
		var unsupported *checkrun.Unsupported
		if !errors.As(err, &unsupported) {
			err = fmt.Errorf("the checker failed: %w", err)
		}
		if os.Getenv("LOADWISE_CHECK_DEBUG") == "1" {
			fmt.Fprintln(os.Stderr, "loadwise-engine: "+err.Error())
		}
		os.Exit(unplannedExitCode)
	}
	os.Stdout.WriteString(result.Stdout)
	os.Stderr.WriteString(result.Stderr)
	os.Exit(result.Code)
}
