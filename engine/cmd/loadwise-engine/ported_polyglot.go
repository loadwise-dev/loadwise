package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/polyglotcli"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

func init() {
	for name, command := range map[string]struct{ checker, pillar string }{
		"perf-polyglot": {"perf", polyglotcli.Performance},
		"rel-polyglot":  {"rel", polyglotcli.Reliability},
		"sec-polyglot":  {"sec", polyglotcli.Security},
	} {
		registerCommand(name, func(args []string) int {
			return runPolyglot([]string{command.checker, "polyglot"}, command.pillar, args)
		})
	}
}

func runPolyglot(name []string, pillar string, args []string) int {
	argv := append(name, args...)
	defer func() {
		if panicked := recover(); panicked != nil {
			plan.DebugDetails(os.Getenv)
			failUnexpectedly(fmt.Errorf("%v", panicked), argv)
		}
	}()
	avoidPowerThrottling()
	output := polyglotcli.Execute(polyglotcli.Invocation{Pillar: pillar, Args: args, Cwd: workingDirectory(),
		PackageRoot: packageRoot(), Getenv: os.Getenv, StdoutTTY: system.IsTerminal(os.Stdout)})
	// A run that opted in to crash reports has the launcher send one, in place of the hint about asking.
	if output.Threw && checkrun.ReportsCrashes(args, os.Getenv) {
		if stderr, hinted := strings.CutSuffix(output.Stderr, checkrun.UnexpectedErrorNote+"\n"); hinted {
			output.Stderr = stderr
			checkrun.LauncherRequest{CrashReport: true}.Send(os.Getenv)
		}
	}
	writeReport(output.Stdout)
	writeStderr(output.Stderr)
	if !output.Threw {
		if prompt := checkrun.ReviewPrompt(argv); prompt != "" {
			writeStderr(prompt + "\n")
		}
	}
	writeStderr(output.Announcement)
	return output.Code
}
