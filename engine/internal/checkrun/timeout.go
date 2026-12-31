package checkrun

import (
	"math"
	"strconv"
	"strings"
	"time"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

const timeoutVariable = "LOADWISE_CHECKER_TIMEOUT_MS"

// maxTimeoutMilliseconds is the longest limit the Node CLI honours, the longest timer setTimeout takes.
const maxTimeoutMilliseconds = math.MaxInt32

var wholeNumber = regexp.MustCompile(`^\d+$`)

// checkerTimeout is the opt-in time limit; zero is no limit, when the variable is unset or not a positive integer.
func checkerTimeout(getenv func(string) string) time.Duration {
	value := strings.TrimSpace(getenv(timeoutVariable))
	if !wholeNumber.MatchString(value) {
		return 0
	}
	milliseconds, err := strconv.ParseInt(value, 10, 64)
	// Only a number too large to hold fails to parse here.
	if err != nil {
		milliseconds = maxTimeoutMilliseconds
	}
	return time.Duration(min(milliseconds, maxTimeoutMilliseconds)) * time.Millisecond
}

// deadline fires when the limit of a check passes; it never fires without one. Its error names the selected checkers.
func deadline(options Options, getenv func(string) string) (<-chan time.Time, func() error) {
	limit := checkerTimeout(getenv)
	if limit == 0 {
		return nil, nil
	}
	check, err := lwconfig.ParseCommandLine(options.Argv, options.Cwd, getenv)
	// A command line that does not parse ends the check before any checker starts.
	if err != nil {
		return nil, nil
	}
	return time.After(limit), func() error { return timedOut(check.Selected, limit) }
}

// timedOut ends a check that passed its limit. The checkers share one scan of one process, so none of them can be
// stopped alone: the limit is on all of them, and no report is printed.
func timedOut(selected []string, limit time.Duration) *plan.Error {
	names := make([]string, len(selected))
	for index, pillar := range selected {
		names[index] = strings.ToUpper(checkerNames[pillar][:1]) + checkerNames[pillar][1:]
	}
	label := names[0] + " checker"
	if len(names) > 1 {
		label = strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1] + " checkers"
	}
	message := "The " + label + " did not finish within " + strconv.FormatInt(limit.Milliseconds(), 10) + " ms (" +
		timeoutVariable + ") and was stopped. Raise or unset " + timeoutVariable + ", or narrow the scan with --workspace or --only."
	return &plan.Error{Message: message, Printed: message + "\n", ExitCode: invalidInputCode}
}
