package checkrun

import (
	"slices"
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

		runs[i] = c.emptySourceRun()
	}
	return runs, c.addContracts(runs)
}

// emptySourceRun is what a source checker prints for a change without a file it reads: printEmptyChangedReport of
// cli-output.ts, or printEmptyChangedScope of security/cli.ts for security alone.
func (c *Context) emptySourceRun() *text.ChildRun {
	sourceCheckers := slices.DeleteFunc(slices.Clone(c.Plan.Check.Selected), func(name string) bool { return name == "maint" })
	securityAlone := slices.Equal(sourceCheckers, []string{"sec"})
	zero := 0
	switch isText := c.Plan.Check.Format == "text"; {
	case isText && securityAlone:
		return &text.ChildRun{Stdout: "No changed JavaScript or TypeScript files.\n"}
	case isText:
		return &text.ChildRun{Stdout: "No changed files to check.\n", FindingCount: &zero}
	case securityAlone:
		return &text.ChildRun{Stdout: `{"scannedFiles":0,"findings":[],"engine":"go"}` + "\n"}
	}
	return &text.ChildRun{Stdout: `{"scannedFiles":0,"findings":[]}` + "\n"}
}

// addContracts merges the contract comparison of a changed-lines check into the reliability run of the selected
// checkers' runs, or makes it that run when no source was scanned: contract documents are not source files.
func (c *Context) addContracts(runs []*text.ChildRun) error {
	check, scope := c.Plan.Check, c.Plan.ChangedLines
	reliability := slices.Index(check.Selected, "rel")
	if scope == nil || scope.Contracts == nil || reliability < 0 {
		return nil
	}
	values := sourceValues{json: check.Format != "text", ignore: check.Values.Ignore}
	if check.Values.MinImpact != nil {
		values.minImpact = *check.Values.MinImpact
	}
	compared, err := c.contractRun(scope.Contracts, scope.Ref, check.Directory, values)
	if err != nil {
		return err
	}
	if runs[reliability] != nil {
		compared, err = mergeContractRun(runs[reliability], compared, values.json)
	}
	runs[reliability] = compared
	return err
}

// comparesContracts is true for the `rel contracts` child whose comparison addContracts reports.
func (c *Context) comparesContracts(child *plan.Child) bool {
	return c.Plan.ChangedLines != nil && c.Plan.ChangedLines.Contracts != nil && len(child.Argv) > 1 && child.Argv[1] == "contracts"
}
