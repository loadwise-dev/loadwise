package checkrun

import (
	"os"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/formats"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/contracts"
)

// ContractsOptions are what `rel contracts` adds to its comparison to print it.
type ContractsOptions struct {
	// Directory is the compared folder; ReportRoot the folder finding paths are relative to.
	Directory  string
	ReportRoot string
	Ref        string
	Settings   *lwconfig.Settings
	JSON       bool
	Ignore     []string
	MinImpact  string
}

// ContractsReport is what `loadwise rel contracts` prints for a comparison, and its exit code.
func ContractsReport(compared *contracts.Report, options ContractsOptions) (*text.ChildRun, error) {
	c := &Context{
		Plan:   &plan.Plan{Check: &lwconfig.CheckOptions{Settings: options.Settings}},
		Env:    StandaloneEnv(options.ReportRoot),
		Getenv: os.Getenv,
	}
	return c.contractRun(compared, options.Ref, options.Directory,
		sourceValues{json: options.JSON, ignore: options.Ignore, minImpact: options.MinImpact})
}

// StandaloneEnv is the finisher's environment of a command that runs in cwd without a scan session.
func StandaloneEnv(cwd string) *finish.Env { return newEnv(cwd, nil) }

// StandaloneSettings is what createSettings makes a command's finishing settings from.
func StandaloneSettings(settings *lwconfig.Settings) finish.SettingsInput {
	return (&Context{Getenv: os.Getenv}).settingsInput(settings, nil)
}

// Renderer renders the structured formats of a standalone command's report.
func Renderer(cwd string) text.Renderer {
	return func(format string, entries []text.Entry) string {
		converted := make([]formats.Entry, len(entries))
		for index, entry := range entries {
			converted[index] = formats.Entry(entry)
		}
		output, err := formats.Render(format, converted, formats.NativeHost(osFS{}, cwd))
		if err != nil {
			panic(err)
		}
		return output
	}
}

// ReviewPrompt is the line promptReview adds after the command argv in an agent session, "" elsewhere.
func ReviewPrompt(argv []string) string {
	c := &Context{Options: Options{Argv: argv}, Getenv: os.Getenv}
	if !c.promptsReview() {
		return ""
	}
	return reviewPrompt
}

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
	if scope == nil || reliability < 0 || scope.Contracts == nil && scope.ContractErr == nil {
		return nil
	}
	values := sourceValues{json: check.Format != "text", ignore: check.Values.Ignore}
	if check.Values.MinImpact != nil {
		values.minImpact = *check.Values.MinImpact
	}
	compared, err := c.comparedContracts(values)
	if err != nil {
		return err
	}
	if runs[reliability] != nil {
		compared, err = mergeContractRun(runs[reliability], compared, values.json)
	}
	runs[reliability] = compared
	return err
}

// addContractsContained is addContracts; a failure of it leaves the reliability checker incomplete, not the check.
func (c *Context) addContractsContained(runs []*text.ChildRun) {
	err := c.guard(func() error { return c.addContracts(runs) })
	if err == nil {
		return
	}
	reliability := slices.Index(c.Plan.Check.Selected, "rel")
	failed := text.ChildRun{}
	if source := runs[reliability]; source != nil {
		failed = *source
	}
	failed.Code = invalidInputExitCode
	failed.Stderr += text.TerminalSafe("The reliability checker did not compare the API contracts: "+err.Error()) +
		"\n" + c.contained()
	runs[reliability] = &failed
}

func (c *Context) comparedContracts(values sourceValues) (*text.ChildRun, error) {
	scope := c.Plan.ChangedLines
	if scope.ContractErr == nil {
		return c.contractRun(scope.Contracts, scope.Ref, c.Plan.Check.Directory, values)
	}
	// `rel contracts` catches its own errors: the message alone, never reported as a crash.
	return &text.ChildRun{Code: invalidInputExitCode, Stderr: text.TerminalSafe(scope.ContractErr.Error()) + "\n"}, nil
}

// comparesContracts is true for the `rel contracts` child whose comparison addContracts reports.
func (c *Context) comparesContracts(child *plan.Child) bool {
	return c.Plan.ChangedLines != nil && (c.Plan.ChangedLines.Contracts != nil || c.Plan.ChangedLines.ContractErr != nil) && len(child.Argv) > 1 && child.Argv[1] == "contracts"
}
