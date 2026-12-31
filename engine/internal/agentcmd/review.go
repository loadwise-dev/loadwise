package agentcmd

import (
	"io"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/agentreview"
)

func init() { agentreview.ReviewDirectory = reviewDirectory }

// runReview answers the subcommands of agentreview, which print and choose their exit code themselves.
func runReview(args []string, stdout, stderr io.Writer) (code int, handled bool) {
	if len(args) == 0 || !slices.Contains(agentreview.Commands, args[0]) {
		return 0, false
	}
	directory, err := WorkingDirectory()
	if err == nil {
		code, err = agentreview.Run(directory, args[0], args[1:], stdout, stderr)
	}
	if err != nil {
		return printFailure(err, isExpected(err) || agentreview.Expected(err), stderr), true
	}
	return code, true
}
