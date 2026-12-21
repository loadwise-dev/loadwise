package checkrun

// Failures a Node checker reports as an expected error: its message alone, with no crash-report line. Any other
// failure still hands the check over.

import (
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
)

// expectedErrorMessage is EXPECTED_CLI_ERROR_RE of lib/shared/system/sentry.ts, the parts a checker of check can reach.
var expectedErrorMessage = regexp.MustCompile(`^(?:Expected (?:an existing|a project directory|a project-relative path|a nonempty)|Invalid |Cannot (?:combine|load) |No (?:supported source files)|.* must be an array\.)`)

// cliUsageErrors are expected whatever their text, as Node throws them as CliUsageError.
var cliUsageErrors = map[string]bool{
	"LOADWISE_MAINT_WORKERS must be a positive integer.": true,
}

const noSourceFiles = "No JavaScript or TypeScript source files to check."

func isExpectedCheckerError(message string) bool {
	return cliUsageErrors[message] || expectedErrorMessage.MatchString(strings.TrimSpace(message))
}

// The engine's maint and source scans report these failures only as the text of what they do not cover.
const (
	maintNoSourcesReason = "a maint scan the engine failed (No supported source files or placement rules in this " +
		"directory. Use --graph for a dependency graph from another language.)"
	sourceNoSourcesReason = "a source checker that fails (" + noSourceFiles + ")"
)

// reportsCrashes is crashReportingRequested of bin/loadwise.ts.
func reportsCrashes(argv []string, getenv func(string) string) bool {
	enabled := getenv("LOADWISE_CRASH_REPORTS")
	return enabled == "1" || enabled == "true" || getenv("LOADWISE_SENTRY_DSN") != "" ||
		slices.Contains(argv, "--report-crashes")
}

// failedRun is the run of a checker that printed only why it could not scan.
func failedRun(notes []string, message string) *text.ChildRun {
	var stderr strings.Builder
	for _, note := range notes {
		stderr.WriteString(note + "\n")
	}
	stderr.WriteString(text.TerminalSafe(message) + "\n")
	return &text.ChildRun{Code: invalidInputExitCode, Stderr: stderr.String()}
}
