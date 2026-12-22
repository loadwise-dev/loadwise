package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// unplannedExitCode ends a check the planner does not cover, so a launcher can fall back to the Node CLI.
const unplannedExitCode = 3

// checkUsage describes the check command.
const checkUsage = `usage: loadwise-engine check [loadwise check flags]
       loadwise-engine check --plan [--plan-requests] [--plan-out <dir>] [--plan-repeat <n>] [loadwise check flags]
Runs ` + "`loadwise check`" + ` in this process and exits with its status, or exits 3 without output when the Node CLI
must run it. With --plan, prints the engine requests it would send first, with the planner's timings.`

// timingsVariable names a file each check appends its phase timings to: a line to read, then its work as JSON for
// scripts/go-engine/cpu-gate.mjs.
const timingsVariable = "LOADWISE_CHECK_TIMINGS"

// runCheck runs `loadwise check <args>`, or plans it when a --plan flag is given.
func runCheck(args []string) {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "--plan" || arg == "--plan-requests" || arg == "--plan-out" || arg == "--plan-repeat" {
			runCheckPlan(args)
			return
		}
	}
	avoidPowerThrottling()
	tuneGC(checkEngines)
	started := time.Now()
	cwd, err := os.Getwd()
	if err != nil {
		fail(err)
	}
	stdoutTTY := system.IsTerminal(os.Stdout)
	var stdoutColumns int
	if stdoutTTY {
		stdoutColumns = system.TerminalColumns(os.Stdout)
	}
	options := checkrun.Options{
		Cwd:           cwd,
		Argv:          append([]string{"check"}, args...),
		PackageRoot:   packageRoot(),
		StdoutTTY:     stdoutTTY,
		StdoutColumns: stdoutColumns,
		StderrTTY:     system.IsTerminal(os.Stderr),
	}
	attempt := beginReplay(options)
	if stored := attempt.Stored(); stored != nil {
		printStored(options, stored, started)
	}
	result, err := recovered(checkrun.Run, options)
	var failure *plan.Error
	var uncovered *checkrun.Unsupported
	switch {
	case errors.As(err, &failure):
		os.Stderr.WriteString(failure.Stderr())
		checkrun.LauncherRequest{CrashReport: failure.Crash}.Send(os.Getenv)
		os.Exit(failure.ExitCode)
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
	storeReplay(attempt, result)
	if file := os.Getenv(timingsVariable); file != "" {
		appendTimings(file, result.Timings.String()+fmt.Sprintf(", process %v", time.Since(started)))
		if work, err := json.Marshal(result.Timings.Work); err == nil {
			appendTimings(file, string(work))
		}
	}
	os.Exit(result.Code)
}

// failUnexpectedly prints a failure Loadwise does not expect, asks the launcher to report it when argv opted in, and
// exits.
func failUnexpectedly(err error, argv []string) {
	stderr, request := checkrun.UnexpectedFailure(err, argv, os.Getenv)
	os.Stderr.WriteString(stderr)
	request.Send(os.Getenv)
	os.Exit(usageExitCode)
}

// recovered turns a panic of run into the error an unexpected failure ends with.
func recovered(run func(checkrun.Options) (*checkrun.Result, error), options checkrun.Options) (result *checkrun.Result, err error) {
	defer func() {
		if panicked := recover(); panicked != nil {
			err = fmt.Errorf("%v", panicked)
		}
	}()
	return run(options)
}

func appendTimings(file, line string) {
	output, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer output.Close()
	fmt.Fprintln(output, line)
}

// runCheckPlan prints the plan of `loadwise check <args>` in the working directory as JSON. --plan-requests inlines
// the requests, --plan-out writes each to <dir>/<child>-<n>.json and --plan-repeat plans n times to time warm runs.
func runCheckPlan(args []string) {
	inline, out, repeat := false, "", 1
	checkArgs := []string{"check"}
	for index := 0; index < len(args); index++ {
		switch args[index] {
		case "--plan":
		case "--plan-requests":
			inline = true
		case "--plan-out", "--plan-repeat":
			if index+1 == len(args) {
				fmt.Fprintln(os.Stderr, checkUsage)
				os.Exit(usageExitCode)
			}
			index++
			if args[index-1] == "--plan-out" {
				out = args[index]
				continue
			}
			count, err := strconv.Atoi(args[index])
			if err != nil || count < 1 {
				fmt.Fprintln(os.Stderr, checkUsage)
				os.Exit(usageExitCode)
			}
			repeat = count
		default:
			checkArgs = append(checkArgs, args[index])
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		fail(err)
	}
	options := plan.Options{PackageRoot: packageRoot()}
	var built *plan.Plan
	timings := []string{}
	for range repeat {
		built, err = options.Build(cwd, checkArgs, nil)
		if err != nil {
			break
		}
		timings = append(timings, built.Timings.String())
	}
	var unsupported *plan.UnsupportedError
	var failure *plan.Error
	switch {
	case errors.As(err, &unsupported):
		fmt.Fprintln(os.Stderr, "loadwise-engine: "+err.Error())
		os.Exit(unplannedExitCode)
	case errors.As(err, &failure):
		fmt.Fprintln(os.Stderr, failure.Message)
		os.Exit(failure.ExitCode)
	case err != nil:
		fail(err)
	}
	if err := printPlan(built, timings, inline, out); err != nil {
		fail(err)
	}
}

// packageRoot is LOADWISE_PACKAGE_ROOT, else the package folder of engine/bin/loadwise-engine.
func packageRoot() string {
	if root := os.Getenv("LOADWISE_PACKAGE_ROOT"); root != "" {
		return root
	}
	executable, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(executable)))
}

type plannedRequest struct {
	Kind    string          `json:"kind"`
	Bytes   int             `json:"bytes"`
	File    string          `json:"file,omitempty"`
	Request json.RawMessage `json:"request,omitempty"`
}

type plannedChild struct {
	Argv     []string         `json:"argv"`
	Notes    []string         `json:"notes,omitempty"`
	Error    *plan.Error      `json:"error,omitempty"`
	Requests []plannedRequest `json:"requests"`
}

func printPlan(built *plan.Plan, timings []string, inline bool, out string) error {
	if out != "" {
		if err := os.MkdirAll(out, 0o755); err != nil {
			return err
		}
	}
	children := []plannedChild{}
	for position, child := range built.Children {
		summary := plannedChild{Argv: child.Argv, Notes: child.Notes, Error: child.Err, Requests: []plannedRequest{}}
		for index, request := range child.Requests {
			entry := plannedRequest{Kind: requestKind(request), Bytes: len(request)}
			if inline {
				entry.Request = request
			}
			if out != "" {
				name := fmt.Sprintf("%d-%s-%d.json", position, strings.Join(child.Argv[:1], ""), index)
				entry.File = filepath.Join(out, name)
				if err := os.WriteFile(entry.File, request, 0o644); err != nil {
					return err
				}
			}
			summary.Requests = append(summary.Requests, entry)
		}
		children = append(children, summary)
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(map[string]any{"notes": built.Notes, "children": children, "timings": timings})
}

// requestKind names a request by its first scan's kind, or "program" for a request of program jobs.
func requestKind(request json.RawMessage) string {
	var envelope struct {
		Scans []struct {
			Kind string `json:"kind"`
		} `json:"scans"`
	}
	if json.Unmarshal(request, &envelope) == nil && len(envelope.Scans) > 0 {
		return envelope.Scans[0].Kind
	}
	return "program"
}
