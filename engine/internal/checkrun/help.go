package checkrun

// --help: the usage of `loadwise check`, checkUsage of bin/loadwise.ts.

import (
	"errors"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

const checkUsage = `Usage: loadwise check [directory] [options]

Scan the current directory or a project directory you supply.
The scan leaves source files untouched.

Examples
  loadwise check
  loadwise check --uncommitted
  loadwise check --only perf,rel
  loadwise check --changed-since origin/main --min-impact high

Scope and configuration
  --only <checkers>                 Run the listed checkers
  --skip <checkers>                 Run every other checker
  --workspace <name|path>           Scope the scan to a workspace (repeatable)
  --uncommitted                     Check staged, unstaged and untracked changes since HEAD
  --staged                          Check lines changed in the Git index
  --changed-since <git-ref>         Check lines changed since a Git ref
  --config <file>                   Use a different Loadwise configuration
  --concurrency <n|auto|off>        Scan independent TypeScript programs on worker threads (default auto)
  --watch                           Refresh the selected checkers after saves and removals
  --online                          Query OSV with lockfile package names and versions

Reports and thresholds
  --json                            Output JSON grouped by checker, with _coverage for incomplete or inapplicable checks
                                    With --watch, print one JSON snapshot per line
  --format <format>                 text, json, sarif, github, gitlab, junit, checkstyle, markdown, html, or editor
  --all-findings                    Also show lower-confidence findings, under their own heading (alias: --include-contextual)
  --confidence                      Add confidence, reasoning and verification guidance to check JSON
  --ignore <rule-id>                Hide findings for a rule (repeatable)
  --min-impact <level>              Select low, medium, high, or critical and above
  --fail-on <contract|all>          Override each checker's exit threshold
  --baseline [file]                 Report findings new since the baseline
  --write-baseline [file]           Record the current findings
  --report-unused-dismissals        Report loadwise-reviewed comments that dismiss nothing (full scan)
  --review                          Save a structured report for agent review (defaults to JSON output)
  --report-crashes                  Opt in to reporting unexpected CLI errors

Use either --only or --skip with comma-separated checker names.
Checkers: perf, rel, maint, sec, a11y. Full names work too.
The default baseline path is loadwise-baseline.json.

Exit codes: 0 passed, 1 findings met the threshold, 2 incomplete scan or invalid input.
Keep the same directory, checker selection and Git filters when previewing fixes.
Use loadwise fix --help for fix options.`

// errHelp stops the plan of a check that only prints its usage.
var errHelp = errors.New("checkrun: --help")

func asksForHelp(argv []string) bool {
	return slices.Contains(argv, "--help") || slices.Contains(argv, "-h")
}

// helpResult is what `loadwise check --help` prints for a valid command line.
func helpResult(argv []string, check *lwconfig.CheckOptions) *Result {
	result := &Result{Stdout: checkUsage + "\n"}
	// bin/loadwise.ts answers --help before anything is parsed, except beside an option only dispatch takes away;
	// then the command line is parsed first, with its notes.
	if slices.ContainsFunc(argv, func(argument string) bool {
		return argument == "--all-findings" || strings.HasPrefix(argument, "--concurrency")
	}) {
		var notes strings.Builder
		writeNotes(&notes, check.Notes, nil)
		result.Stderr = notes.String()
	}
	return result
}
