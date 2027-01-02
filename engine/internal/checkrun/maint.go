package checkrun

import (
	"cmp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/changes"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

// showUnprovenRulesVariable is the variable createSettings reads (LOADWISE_SHOW_UNPROVEN_RULES).
const showUnprovenRulesVariable = "LOADWISE_SHOW_UNPROVEN_RULES"

// failedMaint is the run of a maintainability child that failed.
func (c *Context) failedMaint(notes []string, failure childFailure) (*text.ChildRun, error) {
	runs, err := c.failedChild([]string{"maint"}, notes, failure)
	return runs["maint"], err
}

// maintRun is the maint child from its finished scan to what the parent receives: the maintainability report main
// prints from scanProject's sort on, its stderr and exit status, and the signals reportTextFindings sends.
func (c *Context) maintRun(child *plan.Child) (*text.ChildRun, error) {
	scan := child.Maint.Wait()
	switch {
	case scan.Err != nil:
		return c.failedMaint(scan.Stderr, childFailure{message: scan.Err.Message})
	case scan.NothingToCheck && c.standalone == nil:
		return c.maintWithoutSources(scan), nil
	case scan.Unsupported != "":
		message := cmp.Or(scan.Failure, scan.Unsupported)
		// An error Node expects is the project's, such as an invalid tsconfig; anything else is a failure of the engine.
		return c.failedMaint(scan.Stderr, childFailure{message: message, internal: !isExpectedCheckerError(message)})
	}
	c.containedMaint(scan)
	check := c.check
	values := check.Values
	changed := values.Staged || values.ChangedSince != nil
	format := "text"
	if check.Format != "text" {
		format = "json"
	}
	minImpact := ""
	if values.MinImpact != nil {
		minImpact = *values.MinImpact
	}
	output := text.MaintOptions{
		Format:    format,
		Root:      scan.Root,
		Cwd:       c.Env.Cwd,
		Directory: scan.Directory,
		Values: text.MaintValues{
			Workspace:         values.Workspace,
			Ignore:            scan.Ignore,
			IncludeContextual: values.IncludeContextual,
			Staged:            values.Staged,
			ChangedSince:      values.ChangedSince,
		},
		PolicyHasBoundaries: len(scan.Boundaries) > 0,
		Windows:             c.Env.Path == nodepath.Win32,
	}
	if filename := check.Settings.Filename; filename != "" {
		output.Values.LoadwiseConfig = &filename
	}
	if c.standalone != nil {
		c.standalone.adjustMaint(&output)
	}
	options := &fixOptions{byFile: map[string]*fileOptions{}}
	prepareFixes, attachFixes := c.maintFixes(scan, options)
	maintRun := finish.MaintRun{
		Report:            scan.Report,
		Root:              scan.Root,
		Settings:          finish.NewSettings(c.Env, c.settingsInput(scan.Settings, scan.Ignore)),
		MinImpact:         minImpact,
		IncludeContextual: values.IncludeContextual,
		// A hook stops on any new finding it reports, not only on declared contracts.
		FailOnAll:    values.FailOn != nil && *values.FailOn == "all" || values.FailOn == nil && changed,
		PrepareFixes: prepareFixes,
		AttachFixes:  attachFixes,
		Output:       output,
	}
	filterChanged := changed && c.Plan.ChangedLines != nil && c.Plan.ChangedLines.Maint.Ranges != nil
	if filterChanged {
		maintRun.Output.CheckChangedLines = c.changedFixLines(maintCommand)
	}
	filterWorkspace := len(scan.WorkspaceFolders) > 0
	if filterChanged || filterWorkspace {
		maintRun.ChangedLines = filterChanged
		folders := scan.WorkspaceFolders
		maintRun.FilterFindings = func(findings []*jsv.Object) []*jsv.Object {
			if filterWorkspace {
				findings = filterMaintToWorkspaces(findings, folders)
			}
			if filterChanged {
				findings = changes.FilterMaintToChangedLines(findings, c.Plan.ChangedLines.Maint)
			}
			return findings
		}
	}
	maintRun.Baseline = c.baselineFor(baselineScan{
		checker:        "maint",
		pillar:         "maintainability",
		projectRoot:    scan.Root,
		idRoot:         scan.Root,
		absoluteFileOf: func(file string) string { return c.Env.Resolve(scan.Root, file) },
		scannedPaths:   c.standalone.maintScannedPaths(scan.Root),
		workspaces:     values.Workspace,
		ignoredRules:   scan.Ignore,
		minImpact:      minImpact,
		partial: values.Staged || values.ChangedSince != nil || len(values.Workspace) > 0 || len(scan.Ignore) > 0 ||
			minImpact != "",
		projectRules: scan.Settings.DeclarativeRules,
	})
	outcome := c.Env.FinishMaint(maintRun)
	failureLine := ""
	if outcome.Failure != nil {
		message, err := baselineMessage(outcome.Failure)
		if err != nil {
			return nil, err
		}
		failureLine = failureLines(message)
	}
	var stderr strings.Builder
	for _, line := range append(append([]string{}, scan.Stderr...), options.notes()...) {
		stderr.WriteString(line + "\n")
	}
	stderr.WriteString(outcome.Stderr)
	stderr.WriteString(failureLine)
	run := &text.ChildRun{Code: outcome.Code, Stdout: outcome.Stdout, Stderr: stderr.String()}
	if outcome.Signals.Text {
		count := outcome.Signals.FindingCount
		run.FindingCount = &count
		run.ReviewPlaces = outcome.Signals.ReviewPlaces
		run.HasAutomaticFixes = outcome.Signals.HasAutomaticFixes
	}
	return run, nil
}

// maintWithoutSources is the maintainability run of a check in a project with no file maintainability reads, such as one
// of only Vue templates. The other checkers may still apply. `loadwise maint` itself fails there, as nothing else was
// asked for.
func (c *Context) maintWithoutSources(scan *plan.MaintScan) *text.ChildRun {
	note := "Note: no source files for maintainability in " + c.check.Directory + "; skipped the maintainability checker."
	return &text.ChildRun{Stderr: strings.Join(append(slices.Clone(scan.Stderr), note), "\n") + "\n", NotApplicable: noSupportedSources}
}

// containedMaint says what the scan's report cannot: that files it lists as skipped failed inside Loadwise.
func (c *Context) containedMaint(scan *plan.MaintScan) {
	defects, _ := scan.Report.Array("defects")
	if len(defects) == 0 {
		return
	}
	scan.Report.Delete("defects")
	for _, defect := range defects {
		details, _ := defect.(string)
		plan.DebugDetails(c.Getenv, details)
	}
	scan.Stderr = append(scan.Stderr, strings.TrimSuffix(c.contained(), "\n"))
}

// settingsInput is what createSettings made the child's settings from: the config chain, outermost first, its
// --ignore ids and LOADWISE_SHOW_UNPROVEN_RULES.
func (c *Context) settingsInput(settings *lwconfig.Settings, ignore []string) finish.SettingsInput {
	input := finish.SettingsInput{CLIIgnore: ignore, ShowUnprovenRulesVariable: c.Getenv(showUnprovenRulesVariable)}
	for loaded := settings.Loaded(); loaded != nil; loaded = loaded.Parent {
		config, _ := jsv.Parse(jskit.JSONStringify(loaded.Config))
		object, _ := config.(*jsv.Object)
		input.Chain = append([]finish.ConfigLayer{{Filename: loaded.Filename, Directory: loaded.Directory, Config: object}}, input.Chain...)
	}
	return input
}

// filterMaintToWorkspaces keeps findings whose file lies under one of the selected workspace folders, the same scope
// test the maintainability scan applies.
func filterMaintToWorkspaces(findings []*jsv.Object, folders []string) []*jsv.Object {
	scoped := make([]*jsv.Object, 0, len(findings))
	for _, finding := range findings {
		file, ok := finding.Get("file").(string)
		if !ok {
			continue
		}
		if slices.ContainsFunc(folders, func(folder string) bool {
			return strings.HasPrefix(file, folder+"/")
		}) {
			scoped = append(scoped, finding)
		}
	}
	return scoped
}
