package main

import (
	"os"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tui"
)

func init() { registerCommand("tui", runTui) }

const concurrencyOption = "--concurrency"

// keepConcurrency puts --concurrency where the scans this command starts read it.
func keepConcurrency(args []string) {
	for index, argument := range args {
		if argument == "--" {
			return
		}
		if value, ok := strings.CutPrefix(argument, concurrencyOption+"="); ok {
			_ = os.Setenv("LOADWISE_CONCURRENCY", value)
		} else if argument == concurrencyOption && index+1 < len(args) {
			_ = os.Setenv("LOADWISE_CONCURRENCY", args[index+1])
		}
	}
}

// withoutTui drops --tui before the end-of-options separator.
func withoutTui(args []string) []string {
	end := slices.Index(args, "--")
	kept := []string{}
	for index, argument := range args {
		if argument != "--tui" || (end >= 0 && index > end) {
			kept = append(kept, argument)
		}
	}
	return kept
}

// runTui runs `loadwise check --tui`; argv is that command line.
func runTui(argv []string) int {
	failed := func(err error) int {
		result := standaloneFailure(err)
		writeStderr(result.Stderr)
		return result.Code
	}
	args, err := lwconfig.Preprocess(argv, os.Getenv)
	if err != nil {
		return failed(err)
	}
	keepConcurrency(argv)
	if len(args) > 0 && args[0] == "check" {
		args = args[1:]
	}
	args = withoutTui(args)
	cwd := workingDirectory()
	conflict := lwconfig.NewUsageError(
		"--tui cannot be combined with --json, --format, --open, --review, or --confidence.")
	parsed, err := lwconfig.ParseCommandLine(append([]string{"check"}, args...), cwd, os.Getenv)
	if err != nil {
		// TypeScript refuses --format with --tui before it looks at the format's name.
		if strings.HasPrefix(err.Error(), "--format must be ") {
			return failed(conflict)
		}
		return failed(err)
	}
	values := parsed.Values
	if values.Help {
		runCommandLine(append([]string{"check"}, args...))
		return 0
	}
	for _, note := range parsed.Notes {
		writeStderr(system.StderrSafe(note) + "\n")
	}
	if values.JSON || values.Format != nil || values.Open || values.Review || values.Confidence {
		return failed(conflict)
	}
	if values.Watch {
		return failed(lwconfig.NewUsageError("--watch cannot be combined with --tui."))
	}
	executable, err := os.Executable()
	if err != nil {
		fail(err)
	}
	nodePath := os.Getenv(nodePathVariable)
	if nodePath == "" {
		nodePath, _ = observed.LookPath("node")
	}
	return tui.Run(tui.Options{Node: nodePath,
		Args: args, Project: tui.ProjectOptions{Directory: parsed.Directory, Values: values}, Cwd: cwd,
		Engine: executable, PackageRoot: packageRoot(), Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		Color:      checkrun.SupportsColor(system.IsTerminal(os.Stdout)),
		ErrorColor: checkrun.SupportsColor(system.IsTerminal(os.Stderr)),
	})
}
