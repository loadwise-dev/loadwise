package checkrun

// Failures a Node checker reports: an expected error by its message alone, any other with a line about crash reports.

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// expectedErrorMessage is EXPECTED_CLI_ERROR_RE of lib/shared/system/sentry.ts, with what is wrong in a compiler config.
var expectedErrorMessage = regexp.MustCompile(`^(?:Usage:|Unknown (?:option|.*rule|--)|Choose (?:either |one of )|Option '[^']+' argument|` +
	`Pass one checker name|Expected (?:an existing|a project directory|a project-relative path|a nonempty)|` +
	`--[a-z][a-z-]* (?:must be|is only valid|cannot be combined|supports|accepts|is read-only|apply to)|Invalid |` +
	`Cannot (?:combine|load) |Cannot find (?:tsconfig|jsconfig|config|project|file|directory)\b|` +
	`No (?:tsconfig|inputs were found|supported source files|package-lock\.json|such project directory:)|` +
	`(?:.*\.json\(\d+,\d+\) )?(?:The 'files' list in config file '.*' is empty\.|` +
	`Compiler option '[^']+' requires a value of type |The root value of a '[^']+' file must be an object\.)|` +
	`Baseline not found:|ENOENT:|error TS\d+:|Option '[^']+' must be|Unsupported |.* must be an array\.|` +
	`check never changes (?:source )?files\.|--uncommitted requires a Git repository|` +
	`fix accepts at most one project directory\.|Project directory ".*" (?:does not exist|is not a directory)\.|` +
	`Workspace packages are missing|Trace file contains invalid JSON|` +
	`The Sublime package link at .* has a missing target.|Initialize local review history|` +
	`The (?:Performance|Reliability|Maintainability|Security|Accessibility) scan did not complete|` +
	`.*\.findings contains a finding|--workspace .* matches no workspace package\.)`)

// unexpectedErrorNote follows an error Node did not expect.
const unexpectedErrorNote = "Unexpected Loadwise error. Prefix the command with --report-crashes (or set LOADWISE_CRASH_REPORTS=1) " +
	"to send a crash report with Loadwise diagnostic metadata."

// cliUsageErrors and cliUsageErrorPrefixes are expected whatever their text, as Node throws them as CliUsageError.
var cliUsageErrors = map[string]bool{
	"LOADWISE_MAINT_WORKERS must be a positive integer.":                    true,
	"No JavaScript or TypeScript source files to check.":                    true,
	"--workspace needs a monorepo directory.":                               true,
	"--workspace found no workspace package with JavaScript or TypeScript.": true,
}

var cliUsageErrorPrefixes = []string{
	"Project config does not exist: ",
	"Input path exceeds the parser command size limit: ",
}

func isExpectedCheckerError(message string) bool {
	// A git that is too slow is no fault of Loadwise.
	return strings.Contains(message, system.ErrGitTimeout.Error()) || cliUsageErrors[message] || lwconfig.IsUserMistake(message) ||
		expectedErrorMessage.MatchString(strings.TrimSpace(message)) ||
		slices.ContainsFunc(cliUsageErrorPrefixes, func(prefix string) bool { return strings.HasPrefix(message, prefix) })
}

// UnexpectedErrorNote is the hint a command run whole prints below an unexpected failure.
const UnexpectedErrorNote = unexpectedErrorNote

// ReportsCrashes is reportsCrashes, for the commands the engine runs whole.
func ReportsCrashes(argv []string, getenv func(string) string) bool {
	return reportsCrashes(argv, getenv)
}

// reportsCrashes is crashReportsWanted of lib/shared/system/launcher-request.ts: the option comes first, then an explicit
// choice, then a custom destination. The launcher passes its answer on as LOADWISE_CRASH_REPORTS=1.
func reportsCrashes(argv []string, getenv func(string) string) bool {
	enabled := getenv("LOADWISE_CRASH_REPORTS")
	if lwconfig.CrashFlag(argv) || enabled == "1" || enabled == "true" {
		return true
	}
	return enabled != "0" && enabled != "false" && getenv("LOADWISE_SENTRY_DSN") != ""
}

// failedRun is the run of a checker that printed only why it could not scan.
func failedRun(notes []string, message string) *text.ChildRun {
	var stderr strings.Builder
	for _, note := range notes {
		stderr.WriteString(note + "\n")
	}
	stderr.WriteString(failureLines(message))
	return &text.ChildRun{Code: invalidInputExitCode, Stderr: stderr.String()}
}
