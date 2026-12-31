// Package agentcmd is the `loadwise agent` commands of lib/shared/agent that have moved to Go.
package agentcmd

import (
	"errors"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/agentreview"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// Ported are the subcommands this package answers; the launcher keeps the others in Node.
var Ported = []string{"--help", "-h", "forget", "history", "init", "instructions", "mcp", "pending", "prompt", "triage", "verdicts", "verify"}

const failureCode = 2

// commandError is a failure and whether it is a mistake in what was asked, which gets no unexpected-error note.
type commandError struct {
	message  string
	expected bool
}

func (failure commandError) Error() string { return failure.message }

func usageError(message string) error { return commandError{message, true} }

// expectedMessage is the part of EXPECTED_CLI_ERROR_RE (lib/shared/system/sentry.ts) these commands can meet.
var expectedMessage = regexp.MustCompile(`^(?:Usage:|Unknown (?:option|--)|Option '[^']+' argument|Option '[^']+' must be|Invalid |ENOENT:)`)

func isExpected(err error) bool {
	var failure commandError
	var usage fixhistory.UsageError
	if errors.As(err, &usage) || errors.As(err, &failure) && failure.expected {
		return true
	}
	return expectedMessage.MatchString(strings.TrimSpace(err.Error()))
}

// Run answers `loadwise agent <args>` and returns the exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "init" {
		return RunInit(args[1:], installation(), stdout, stderr)
	}
	if len(args) > 0 && args[0] == "mcp" {
		return runMCP(args[1:], stdout, stderr)
	}
	if code, handled := runReview(args, stdout, stderr); handled {
		return code
	}
	output, err := run(args)
	if err == nil {
		io.WriteString(stdout, output+"\n")
		return 0
	}
	return printFailure(err, isExpected(err), stderr)
}

// printFailure prints a failed command as the Node CLI does and returns its exit code.
func printFailure(err error, expected bool, stderr io.Writer) int {
	message := system.TerminalSafe(err.Error())
	// A run that opted in sends the report of an unexpected failure in place of the hint about asking.
	switch {
	case expected:
	case !crashReportsWanted():
		message += "\nUnexpected Loadwise error. Prefix the command with --report-crashes (or set LOADWISE_CRASH_REPORTS=1) to send a crash report with Loadwise diagnostic metadata."
	case SendCrashReport([]string{"agent"}):
		message += "\nSent a crash report with Loadwise diagnostic metadata."
	}
	io.WriteString(stderr, system.EscapeWorkflowCommands(message)+"\n")
	return failureCode
}

func isHelp(args []string) bool { return len(args) == 1 && (args[0] == "--help" || args[0] == "-h") }

func run(args []string) (string, error) {
	if isHelp(args) {
		return usage, nil
	}
	if len(args) == 0 || !slices.Contains(Ported, args[0]) {
		return "", usageError(usage)
	}
	rest := args[1:]
	switch args[0] {
	case "instructions":
		return runInstructions(rest)
	case "prompt":
		return runPrompt(rest)
	case "pending":
		return runPending(rest)
	case "forget":
		return runForget(rest)
	case "history":
		return runHistory(rest)
	}
	return "", usageError(usage)
}

func runInstructions(args []string) (string, error) {
	const instructionsUsage = "Usage: loadwise agent instructions"
	if len(args) == 1 && isHelp(args) {
		return instructionsUsage, nil
	}
	if len(args) > 0 {
		return "", usageError(instructionsUsage)
	}
	return reviewInstructions("- Follow the project’s configured edit permissions. Otherwise, an explicit fix request authorizes edits in scope. Ask before editing incidental findings."), nil
}

func boolean(name, short string) lwconfig.Option {
	return lwconfig.Option{Name: name, Short: short, Type: "boolean"}
}

func stringOption(name string) lwconfig.Option { return lwconfig.Option{Name: name, Type: "string"} }

const promptUsage = "Usage: loadwise agent prompt [--pr] [--changed-since git-ref] [--checkers perf,rel] [--report-fp]"

var (
	checkerList = regexp.MustCompile(`(?i)^[a-z0-9]+(,[a-z0-9]+)*$`)
	gitRef      = regexp.MustCompile(`^[A-Za-z0-9_./~^@{}+-]+$`)
)

func runPrompt(args []string) (string, error) {
	parsed, err := lwconfig.ParseArgs(args, []lwconfig.Option{
		boolean("help", "h"), boolean("pr", ""), stringOption("changed-since"), stringOption("checkers"), boolean("report-fp", ""),
	})
	if err != nil {
		return "", parseFailure(err)
	}
	if parsed.Booleans["help"] {
		return promptUsage, nil
	}
	if len(parsed.Positionals) > 0 {
		return "", usageError(promptUsage)
	}
	checkers := "perf,rel"
	if given := jskit.Trim(parsed.Strings["checkers"]); given != "" {
		checkers = given
	}
	if !checkerList.MatchString(checkers) {
		return "", usageError(promptUsage)
	}
	changedSince, changed := parsed.Strings["changed-since"]
	if !changed && parsed.Booleans["pr"] {
		changedSince, changed = "origin/main", true
	}
	if changed && !gitRef.MatchString(changedSince) {
		return "", usageError(promptUsage)
	}
	return buildPrompt(checkers, changedSince, parsed.Booleans["report-fp"]), nil
}

func buildPrompt(checkers, changedSince string, reportFalsePositives bool) string {
	selection := "--only " + checkers
	if changedSince != "" {
		windows := os.PathSeparator == '\\'
		for _, argument := range text.OptionArguments("--changed-since", changedSince) {
			selection += " " + text.QuoteArgument(argument, windows)
		}
	}
	prompt := strings.NewReplacer("{selection}", selection, "{checkers}", checkers).Replace(promptTemplate)
	if reportFalsePositives {
		prompt += promptReportSection
	}
	return prompt
}

// parseFailure keeps what Node does with parseArgs errors: only a bad option value is a known mistake by its code;
// the others are by their wording.
func parseFailure(err error) error {
	var failure *lwconfig.Error
	if errors.As(err, &failure) {
		return commandError{failure.Message, failure.Usage}
	}
	return err
}

// noPositionals is parseArgs without allowPositionals.
func noPositionals(parsed *lwconfig.ParsedArgs) error {
	if len(parsed.Positionals) == 0 {
		return nil
	}
	return errors.New("Unexpected argument '" + parsed.Positionals[0] + "'. This command does not take positional arguments")
}

func runPending(args []string) (string, error) {
	parsed, err := lwconfig.ParseArgs(args, []lwconfig.Option{boolean("help", "h")})
	if err != nil {
		// parseArgs without allowPositionals does not suggest '--'.
		var failure *lwconfig.Error
		if errors.As(err, &failure) {
			failure.Message, _, _ = strings.Cut(failure.Message, ". To specify a positional argument")
		}
		return "", parseFailure(err)
	}
	if err := noPositionals(parsed); err != nil {
		return "", err
	}
	if parsed.Booleans["help"] {
		return "Usage: loadwise agent pending", nil
	}
	directory, err := WorkingDirectory()
	if err != nil {
		return "", err
	}
	files, err := pendingReviews(directory)
	if err != nil {
		return "", err
	}
	return jsv.MustStringify(jsv.NewObject(jsv.Member{Key: "files", Value: files}), 2), nil
}

func optionalString(parsed *lwconfig.ParsedArgs, name string) *string {
	if value, given := parsed.Strings[name]; given {
		return &value
	}
	return nil
}

func runForget(args []string) (string, error) {
	parsed, err := lwconfig.ParseArgs(args, []lwconfig.Option{stringOption("rule"), stringOption("file"), boolean("help", "h")})
	if err != nil {
		return "", parseFailure(err)
	}
	if parsed.Booleans["help"] {
		return agentreview.TriageUsage, nil
	}
	if len(parsed.Positionals) > 0 {
		return "", usageError(agentreview.TriageUsage)
	}
	directory, err := WorkingDirectory()
	if err != nil {
		return "", err
	}
	forgotten, err := fixhistory.Forget(directory, fixhistory.Selection{
		Rule: optionalString(parsed, "rule"), File: optionalString(parsed, "file"),
	})
	if err != nil {
		return "", err
	}
	return `{"forgotten":` + strconv.Itoa(forgotten) + `}`, nil
}

func runHistory(args []string) (string, error) {
	if len(args) == 1 && isHelp(args) {
		return "Usage: loadwise agent history [checkers...]\n" +
			"Use short or full checker names separated by spaces or commas, for example perf,rel or performance reliability.", nil
	}
	directory, err := WorkingDirectory()
	if err != nil {
		return "", err
	}
	report, err := fixhistory.Report(directory, args)
	if err != nil {
		return "", err
	}
	return jsv.MustStringify(report, 0), nil
}
