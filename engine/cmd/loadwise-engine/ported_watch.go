package main

import (
	"os"

	"github.com/loadwise-dev/loadwise/engine/internal/watch"
)

func init() { registerCommand("watch", runWatch) }

// runWatch runs `loadwise check --watch` or `loadwise perf|rel|a11y --watch`; args is that command line.
func runWatch(args []string) int {
	executable, err := os.Executable()
	if err != nil {
		fail(err)
	}
	code, err := watch.Run(watch.Options{Argv: args, Cwd: workingDirectory(), Engine: executable,
		Stdout: os.Stdout, Stderr: os.Stderr})
	if err != nil {
		result := standaloneFailure(err)
		writeStderr(result.Stderr)
		return result.Code
	}
	return code
}
