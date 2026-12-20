package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/plan"
)

// unplannedExitCode ends a check the planner does not cover, so a launcher can fall back to the Node CLI.
const unplannedExitCode = 3

// checkUsage describes the debug check command, which only plans: it scans nothing yet.
const checkUsage = `usage: loadwise-engine check [--plan-requests] [--plan-out <dir>] [--plan-repeat <n>] [loadwise check flags]
Prints the engine requests ` + "`loadwise check`" + ` would send first, with the planner's timings.`

// runCheck prints the plan of `loadwise check <args>` in the working directory as JSON. --plan-requests inlines the
// requests, --plan-out writes each to <dir>/<child>-<n>.json and --plan-repeat plans n times to time warm runs.
func runCheck(args []string) {
	inline, out, repeat := false, "", 1
	checkArgs := []string{"check"}
	for index := 0; index < len(args); index++ {
		switch args[index] {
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
