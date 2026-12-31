package main

import (
	"os"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
)

// `loadwise baseline prune`, which runs the check it prunes against.
func init() {
	registerCommand("baseline", func(args []string) int {
		avoidPowerThrottling()
		tuneGC(checkEngines)
		exportConcurrency(args)
		runThrowing([]string{"baseline"}, args, checkrun.RunBaseline)
		return 0
	})
}

// exportConcurrency puts --concurrency where the scan reads it, as bin/loadwise.ts does for its engine child.
func exportConcurrency(args []string) {
	if end := slices.Index(args, "--"); end >= 0 {
		args = args[:end]
	}
	for index, argument := range args {
		value, attached := strings.CutPrefix(argument, "--concurrency=")
		if argument == "--concurrency" && index+1 < len(args) {
			value, attached = args[index+1], true
		}
		if attached {
			os.Setenv("LOADWISE_CONCURRENCY", value)
		}
	}
}
