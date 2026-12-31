package main

import (
	"os"

	"github.com/loadwise-dev/loadwise/engine/internal/fix"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

// `loadwise fix`, and `loadwise perf|rel|maint|sec|a11y --fix` as `checker-fix <checker> ...`. They print as they go: the
// scan's scope is on screen while the scan runs, and each question while it waits for its answer.
func init() {
	registerCommand("fix", func(args []string) int {
		return runFixCommand([]string{"fix"}, args, func() (int, error) {
			argv, err := lwconfig.Preprocess(append([]string{"fix"}, args...), os.Getenv)
			if err != nil {
				return 0, err
			}
			return fix.Run(fixSession(), argv[1:])
		})
	})
	registerCommand("checker-fix", func(args []string) int {
		if len(args) == 0 {
			return usageExitCode
		}
		return runFixCommand(args[:1], args[1:], func() (int, error) { return fix.RunChecker(fixSession(), args) })
	})
}

func runFixCommand(name, args []string, run func() (int, error)) int {
	avoidPowerThrottling()
	tuneGC(checkEngines)
	exportConcurrency(args)
	runWhole(name, args, func() commandResult {
		code, err := run()
		if err != nil {
			return standaloneFailure(err)
		}
		return commandResult{Code: code}
	})
	return 0
}

func fixSession() *fix.Session {
	nodePath := os.Getenv(nodePathVariable)
	if nodePath == "" {
		nodePath, _ = observed.LookPath("node")
	}
	return fix.NewSession(workingDirectory(), packageRoot(), nodePath)
}
