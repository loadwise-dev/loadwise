package main

import (
	"os"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// runChecker runs `loadwise perf|rel|maint|sec|a11y <args>`, args starting with the checker, and exits with its
// status.
func runChecker(args []string) {
	avoidPowerThrottling()
	tuneGC(checkEngines)
	cwd, err := currentDirectory()
	if err != nil {
		failUnexpectedly(err, args)
	}
	options := checkrun.Options{Cwd: cwd, Argv: args, PackageRoot: packageRoot(),
		StdoutTTY: system.IsTerminal(os.Stdout), StderrTTY: system.IsTerminal(os.Stderr)}
	result, err := recovered(checkrun.RunStandalone, options)
	if err != nil {
		failUnexpectedly(err, options.Argv)
	}
	os.Stdout.WriteString(result.Stdout)
	os.Stderr.WriteString(result.Stderr)
	result.Launcher.Send(os.Getenv)
	os.Exit(result.Code)
}
