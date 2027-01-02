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
	"github.com/loadwise-dev/loadwise/engine/internal/functioncache"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// planUsage describes the plan command, which is for developing the engine.
const planUsage = `usage: loadwise-engine plan [--plan-requests] [--plan-out <dir>] [--plan-repeat <n>] [loadwise check flags]
Prints the engine requests ` + "`loadwise check`" + ` would send first, with the planner's timings.`

// timingsVariable names a file each check appends its phase timings to: a line to read, then its work as JSON for
// scripts/go-engine/cpu-gate.mjs.
const timingsVariable = "LOADWISE_CHECK_TIMINGS"

// runCheck runs `loadwise check <args>`.
func runCheck(args []string) {
	runCheckArguments(append([]string{"check"}, args...))
}

// runCommandLine runs `loadwise <args>` when that is a check: `loadwise`, `loadwise <directory>` or a leading
// --report-crashes before "check".
func runCommandLine(args []string) {
	cwd, err := currentDirectory()
	if err != nil {
		failUnexpectedly(err, args)
	}
	argv, err := lwconfig.CheckArguments(args, cwd, os.Getenv)
	var failure *lwconfig.Error
	switch {
	case errors.As(err, &failure):
		writeStderr(failure.Stderr())
		os.Exit(failure.ExitCode())
	case err != nil:
		failUnexpectedly(err, args)
	}
	runCheckArguments(argv)
}

// runCheckArguments runs the check of argv, which starts with "check", and exits with its status.
func runCheckArguments(argv []string) {
	avoidPowerThrottling()
	tuneGC(checkEngines)
	started := time.Now()
	cwd, err := currentDirectory()
	if err != nil {
		failUnexpectedly(err, argv)
	}
	stdoutTTY := system.IsTerminal(os.Stdout)
	var stdoutColumns int
	if stdoutTTY {
		stdoutColumns = system.TerminalColumns(os.Stdout)
	}
	options := checkrun.Options{
		Cwd:           cwd,
		Argv:          argv,
		PackageRoot:   packageRoot(),
		StdoutTTY:     stdoutTTY,
		StdoutColumns: stdoutColumns,
		StderrTTY:     system.IsTerminal(os.Stderr),
	}
	attempt := beginReplay(options)
	if stored := attempt.Stored(); stored != nil {
		printStored(options, stored, started)
	}
	if attempt != nil {
		options.Functions = functioncache.New(attempt.PreviousFacts())
	}
	stopProgress := startCheckProgress(options, os.Stderr, 2*time.Second)
	result, err := recovered(checkrun.Run, options)
	stopProgress()
	var failure *plan.Error
	switch {
	case errors.As(err, &failure):
		writeStderr(failure.Stderr())
		checkrun.LauncherRequest{CrashReport: failure.Crash}.Send(os.Getenv)
		os.Exit(failure.ExitCode)
	case err != nil:
		failUnexpectedly(err, options.Argv)
	}
	writeReport(result.Stdout)
	writeStderr(result.Stderr)
	result.Launcher.Send(os.Getenv)
	if options.Functions != nil {
		attempt.SetFacts(options.Functions.Encode())
	}
	storeReplay(attempt, result)
	if file := os.Getenv(timingsVariable); file != "" {
		appendTimings(file, result.Timings.String()+fmt.Sprintf(", process %v", time.Since(started)))
		if work, err := marshalTimingWork(result.Timings.Work, options.Functions); err == nil {
			appendTimings(file, string(work))
		}
	}
	exit(result.Code)
}

// Counts describe this check's syntax facts, not whether the replay store
// committed them. A whole-result hit exits before any compiler work is done.
func marshalTimingWork(work protocol.Timings, functions *functioncache.Index) ([]byte, error) {
	if functions == nil {
		return json.Marshal(work)
	}
	metrics := struct {
		protocol.Timings
		FunctionFacts struct {
			Previous int `json:"previous"`
			Reused   int `json:"reused"`
			Recorded int `json:"recorded"`
		} `json:"functionFacts"`
	}{Timings: work}
	facts := &metrics.FunctionFacts
	facts.Previous, facts.Reused, facts.Recorded = functions.Stats()
	return json.Marshal(metrics)
}

// failUnexpectedly prints a failure Loadwise does not expect, asks the launcher to report it when argv opted in, and
// exits.
func failUnexpectedly(err error, argv []string) {
	stderr, request := checkrun.UnexpectedFailure(err, argv, os.Getenv)
	writeStderr(stderr)
	request.Send(os.Getenv)
	os.Exit(usageExitCode)
}

// recovered turns a panic of run into the error an unexpected failure ends with.
func recovered(run func(checkrun.Options) (*checkrun.Result, error), options checkrun.Options) (result *checkrun.Result, err error) {
	defer func() {
		if panicked := recover(); panicked != nil {
			plan.DebugDetails(os.Getenv)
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
		case "--plan-requests":
			inline = true
		case "--plan-out", "--plan-repeat":
			if index+1 == len(args) {
				fmt.Fprintln(os.Stderr, planUsage)
				os.Exit(usageExitCode)
			}
			index++
			if args[index-1] == "--plan-out" {
				out = args[index]
				continue
			}
			count, err := strconv.Atoi(args[index])
			if err != nil || count < 1 {
				fmt.Fprintln(os.Stderr, planUsage)
				os.Exit(usageExitCode)
			}
			repeat = count
		default:
			checkArgs = append(checkArgs, args[index])
		}
	}
	cwd, err := currentDirectory()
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
	var failure *plan.Error
	switch {
	case errors.As(err, &failure):
		writeStderr(failure.Message + "\n")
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
		requests, err := plannedRequests(position, child, inline, out)
		if err != nil {
			return err
		}
		children = append(children, plannedChild{Argv: child.Argv, Notes: child.Notes, Error: child.Err, Requests: requests})
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(map[string]any{"notes": built.Notes, "children": children, "timings": timings})
}

// plannedRequests lists a child's requests, writing each to the folder out when there is one.
func plannedRequests(position int, child plan.Child, inline bool, out string) ([]plannedRequest, error) {
	requests := []plannedRequest{}
	for index, request := range child.Requests {
		entry := plannedRequest{Kind: requestKind(request), Bytes: len(request)}
		if inline {
			entry.Request = request
		}
		if out != "" {
			name := fmt.Sprintf("%d-%s-%d.json", position, strings.Join(child.Argv[:1], ""), index)
			entry.File = filepath.Join(out, name)
			if err := os.WriteFile(entry.File, request, 0o644); err != nil {
				return nil, err
			}
		}
		requests = append(requests, entry)
	}
	return requests, nil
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
