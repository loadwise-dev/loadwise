package checkrun

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
)

// changedShortCircuitRuns builds the exact per-checker ChildRun outputs when a changed-lines
// run exits before scanning (empty change set or git read error).
func (c *Context) changedShortCircuitRuns() []*text.ChildRun {
	check := c.Plan.Check
	scope := c.Plan.ChangedLines
	isText := check.Format == "text"
	hint := plan.UnexpectedErrorHint()
	runs := make([]*text.ChildRun, len(check.Selected))
	firstSource := true
	for i, pillar := range check.Selected {
		if pillar == "maint" {
			if scope.MaintErr != nil {
				runs[i] = &text.ChildRun{
					Code:   invalidInputCode,
					Stderr: scope.MaintErr.Error() + "\n" + hint + "\n",
				}
				continue
			}
			if isText {
				zero := 0
				runs[i] = &text.ChildRun{Code: 0, Stdout: "", FindingCount: &zero}
			} else {
				runs[i] = &text.ChildRun{
					Code:   0,
					Stdout: `{"mode":"source","scannedFiles":0,"findings":[],"contractFindingCount":0}` + "\n",
				}
			}
			continue
		}

		// Source pillars (perf, rel, sec, a11y).
		if scope.SourceErr != nil {
			var stderr strings.Builder
			if firstSource {
				stderr.WriteString(scope.SourceErr.Error() + "\n" + hint + "\n")
				firstSource = false
			}
			if pillar == "rel" && scope.ContractRefErr != "" {
				stderr.WriteString(scope.ContractRefErr + "\n")
			}
			runs[i] = &text.ChildRun{
				Code:   invalidInputCode,
				Stderr: stderr.String(),
			}
			continue
		}

		if isText {
			stdout := "No changed files to check.\n"
			if pillar == "rel" && !scope.Staged {
				stdout += "Reliability: 0 files compared, 0 breaking changes.\n"
			}
			zero := 0
			runs[i] = &text.ChildRun{Code: 0, Stdout: stdout, FindingCount: &zero}
		} else {
			runs[i] = &text.ChildRun{
				Code:   0,
				Stdout: `{"scannedFiles":0,"findings":[]}` + "\n",
			}
		}
	}
	return runs
}
