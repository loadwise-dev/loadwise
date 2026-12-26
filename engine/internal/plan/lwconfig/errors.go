package lwconfig

import (
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// InvalidInputCode is the exit code of `loadwise check` when it cannot run: invalid flags, a missing directory, an
// invalid config.
const InvalidInputCode = 2

// unexpectedErrorNote is the line bin/loadwise.ts adds below an error that is not a known usage or input error.
const unexpectedErrorNote = "Unexpected Loadwise error. Prefix the command with --report-crashes (or set LOADWISE_CRASH_REPORTS=1) to send a crash report with Loadwise diagnostic metadata."

// Error is an error `loadwise check` reports before any checker runs. Message is the text of the thrown Error;
// Usage marks a CliUsageError or a parseArgs value error, which bin/loadwise.ts never treats as a crash.
type Error struct {
	Message string
	Usage   bool
	// Plain marks an error bin/loadwise.ts prints as is, before dispatch (an invalid --concurrency).
	Plain bool
}

func (e *Error) Error() string { return e.Message }

// ExitCode is the exit code the CLI ends with.
func (e *Error) ExitCode() int { return InvalidInputCode }

// Stderr is everything the CLI prints for the error, all of it on stderr and nothing on stdout: the message with
// control characters replaced (describeCrash), then the crash-report hint when isExpectedCliError does not know the
// message. Crash reporting itself (--report-crashes, LOADWISE_SENTRY_DSN) is not modelled.
func (e *Error) Stderr() string {
	if e.Plain {
		return e.Message + "\n"
	}
	text := terminalSafe(e.Message) + "\n"
	// A git that is too slow is no fault of Loadwise.
	expected := e.Usage || IsUserMistake(e.Message) || strings.Contains(e.Message, system.ErrGitTimeout.Error())
	if !expected && !expectedCliError().Test(strings.TrimSpace(terminalSafe(e.Message))) {
		text += unexpectedErrorNote + "\n"
	}
	return text
}

func newError(message string) *Error { return &Error{Message: message} }

func usageError(message string) *Error { return &Error{Message: message, Usage: true} }

var expectedCliError = sync.OnceValue(func() *jsre.Regexp {
	return jsre.MustCompile(registry().ExpectedCliError, "")
})

// terminalSafe is terminalSafe of lib/shared/system/terminal-safe.ts: control characters other than a newline, a
// tab and a line-ending carriage return, and bidi controls, become U+FFFD.
func terminalSafe(text string) string {
	runes := []rune(text)
	var builder strings.Builder
	for index, character := range runes {
		switch {
		case character == '\r':
			if index+1 == len(runes) || runes[index+1] == '\n' {
				builder.WriteRune(character)
			} else {
				builder.WriteRune('\uFFFD')
			}
		case character == '\n' || character == '\t':
			builder.WriteRune(character)
		case character < 0x20 || (character >= 0x7f && character <= 0x9f) || isBidiControl(character):
			builder.WriteRune('\uFFFD')
		default:
			builder.WriteRune(character)
		}
	}
	return builder.String()
}

func isBidiControl(character rune) bool {
	switch {
	case character == 0x061C, character == 0x200E, character == 0x200F:
		return true
	case character >= 0x202A && character <= 0x202E:
		return true
	case character >= 0x2066 && character <= 0x2069:
		return true
	}
	return false
}
