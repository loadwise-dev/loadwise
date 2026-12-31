package main

import (
	"os"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// `loadwise sec deps`, the known-vulnerability check of a lockfile.
func init() {
	registerCommand("sec-deps", func(args []string) int {
		runThrowing([]string{"sec", "deps"}, args, checkrun.RunDependencies)
		return 0
	})
}

// runThrowing runs a command of internal/checkrun whose error is what the command throws, after the lines it printed.
func runThrowing(name, args []string, command func(checkrun.Options) (*checkrun.Result, error)) {
	runWhole(name, args, func() commandResult {
		options := checkrun.Options{Cwd: workingDirectory(), Argv: args, PackageRoot: packageRoot(),
			StdoutTTY: system.IsTerminal(os.Stdout), StderrTTY: system.IsTerminal(os.Stderr)}
		result, err := command(options)
		if err != nil {
			failed := standaloneFailure(err)
			failed.Stderr = result.Stderr + failed.Stderr
			return failed
		}
		return commandResult{Stdout: result.Stdout, Stderr: result.Stderr, Code: result.Code}
	})
}
