package checkrun

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
)

// maintWithoutChanges is the maintainability child of a changed-lines run that has no file to scan or cannot read
// the changes; nil when it scans.
func (c *Context) maintWithoutChanges() *text.ChildRun {
	scope := c.Plan.ChangedLines
	switch {
	case scope == nil:
		return nil
	case scope.MaintErr != nil:
		return &text.ChildRun{Code: invalidInputCode, Stderr: scope.MaintErr.Error() + "\n" + plan.UnexpectedErrorHint() + "\n"}
	case !scope.MaintEmpty:
		return nil
	case c.Plan.Check.Format == "text":
		zero := 0
		return &text.ChildRun{FindingCount: &zero}
	}
	return &text.ChildRun{Stdout: `{"mode":"source","scannedFiles":0,"findings":[],"contractFindingCount":0}` + "\n"}
}

// changedShortCircuitRuns builds the exact per-checker ChildRun outputs when a changed-lines
// run exits before scanning (empty change set or git read error).
func (c *Context) changedShortCircuitRuns() ([]*text.ChildRun, error) {
	check := c.Plan.Check
	scope := c.Plan.ChangedLines
	hint := plan.UnexpectedErrorHint()
	runs := make([]*text.ChildRun, len(check.Selected))
	firstSource := true
	for i, pillar := range check.Selected {
		if pillar == "maint" {
			runs[i] = c.maintWithoutChanges()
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

		run, err := c.emptySourceRun(pillar)
		if err != nil {
			return nil, err
		}
		runs[i] = run
	}
	return runs, nil
}

// emptySourceRun is what a source checker prints for a change without a file it reads (printEmptyChangedReport of
// cli-output.ts). The reliability report still carries the contracts child, whose documents are not source files.
func (c *Context) emptySourceRun(pillar string) (*text.ChildRun, error) {
	check := c.Plan.Check
	scope := c.Plan.ChangedLines
	isText := check.Format == "text"
	run := &text.ChildRun{Stdout: `{"scannedFiles":0,"findings":[]}` + "\n"}
	if isText {
		zero := 0
		run = &text.ChildRun{Stdout: "No changed files to check.\n", FindingCount: &zero}
	}
	if pillar != "rel" || scope.Contracts == nil {
		return run, nil
	}
	values := sourceValues{json: !isText, ignore: check.Values.Ignore}
	if check.Values.MinImpact != nil {
		values.minImpact = *check.Values.MinImpact
	}
	compared, err := c.contractRun(scope.Contracts, scope.Ref, check.Directory, values)
	if err != nil {
		return nil, err
	}
	return mergeContractRun(run, compared, values.json)
}
