package checkrun

// --online: internal/depscan looks the lockfile up beside the scan. Its report joins the security report before ids,
// filters, baseline and exit code.

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/depscan"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/secfiles"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// dependencyScan is what the lookup of a folder answered.
type dependencyScan struct {
	// report is depscan.Scan's result; nil when the lookup failed with failure.
	report  *jsv.Object
	failure string
	// expected says the Node CLI prints failure without its unexpected-error hint.
	expected bool
	// notes are the coverage notes the lookup printed.
	notes string
}

type dependencyLookup func() (*dependencyScan, error)

// startSourceExtras is plan.Options.StartSchemaScan: it also starts the dependency lookup of a source child that
// runs under --online, so the lookup overlaps the program scans.
func (c *Context) startSourceExtras(argv []string, source *workspace.Source) plan.SchemaFindings {
	if slices.Contains(argv, "--online") && slices.Contains(source.Commands, "sec") {
		c.dependencyLookupOf(c.Env.Resolve(source.Directory))
	}
	return c.startSchemaScan(argv, source)
}

// dependencyLookupOf is the one lookup of a folder, started on first use.
func (c *Context) dependencyLookupOf(directory string) dependencyLookup {
	start, _ := c.dependencyLookups.LoadOrStore(directory, sync.OnceValue(func() dependencyLookup {
		return c.startDependencyLookup(directory)
	}))
	return start.(func() dependencyLookup)()
}

// dependencyOptions reads the machine's settings as the check does.
func (c *Context) dependencyOptions() depscan.Options {
	options := depscan.Options{Getenv: c.Getenv}
	if c.Options.Getenv != nil {
		options.LookupEnv = func(name string) (string, bool) {
			value := c.Getenv(name)
			return value, value != ""
		}
	}
	return options
}

func (c *Context) startDependencyLookup(directory string) dependencyLookup {
	ctx := c.lookupContext
	if ctx == nil {
		// Standalone checkers have no shared check deadline.
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		scan := c.failedLookup(err, "")
		return func() (*dependencyScan, error) { return scan, nil }
	}
	var (
		scan *dependencyScan
		done = make(chan struct{})
	)
	go func() {
		defer close(done)
		var report *jsv.Object
		var printed string
		var failure error
		if err := c.guard(func() error {
			report, printed, failure = depscan.Scan(ctx, c.dependencyOptions(), directory)
			return nil
		}); err != nil {
			scan = c.failedLookup(err, printed)
			return
		}
		scan = &dependencyScan{report: report, notes: printed}
		if failure != nil {
			scan.failure = text.TerminalSafe(failure.Error())
			scan.expected = isExpectedCheckerError(failure.Error())
		}
		c.reportLookupCrash(scan)
	}()
	return func() (*dependencyScan, error) {
		<-done
		return scan, nil
	}
}

// failedLookup is a lookup that gave no answer.
func (c *Context) failedLookup(err error, notes string) *dependencyScan {
	scan := &dependencyScan{failure: text.TerminalSafe("The dependency lookup did not finish: " + err.Error()), notes: notes}
	c.reportLookupCrash(scan)
	return scan
}

// reportLookupCrash replaces the hint about crash reports with a report in a run that opted in.
func (c *Context) reportLookupCrash(scan *dependencyScan) {
	if scan.failed() && !scan.expected && reportsCrashes(c.Options.Argv, c.Getenv) {
		c.crashed.Store(true)
		scan.expected = true
	}
}

// onlineSecurity says the security checker looks dependencies up, so it reports even without a changed source file.
func (c *Context) onlineSecurity(commands []string) bool {
	return c.check.Values.Online && slices.Contains(commands, "sec")
}

// failed is false for a check without --online, which has no scan.
func (scan *dependencyScan) failed() bool { return scan != nil && scan.report == nil }

// addTo is the dependency part of reportPillar (cli-scan.ts) for the security report. It returns the line a failed
// lookup prints instead of the report: the message alone, or all that a checker process of its own prints.
func (scan *dependencyScan) addTo(report *jsv.Object, ownProcess bool) []string {
	if scan == nil {
		return nil
	}
	if scan.failed() {
		if ownProcess {
			return []string{strings.TrimSuffix(scan.failureLines(), "\n")}
		}
		return []string{scan.failure}
	}
	findings, _ := report.Get("findings").([]any)
	added, _ := scan.report.Get("findings").([]any)
	report.Set("findings", slices.Concat(findings, added))
	scanned, _ := report.Get("scannedFiles").(float64)
	lockfiles, _ := scan.report.Get("scannedFiles").(float64)
	report.Set("scannedFiles", scanned+lockfiles)
	report.Set("scannedPackages", scan.report.Get("scannedPackages"))
	report.Set("dependencyCoverage", scan.report.Get("dependencyCoverage"))
	return nil
}

// addSecurityNotes appends what the security checker prints for its project files and lockfile: under --online the
// lookup's notes and its report, else the offline note, which a changed-lines check leaves out. A security process of
// its own (security/cli.ts) prints the lockfile part first, and a failed lookup ends it there.
func (c *Context) addSecurityNotes(stderr, fileNotes []string, directory string, online, ownProcess bool) (*dependencyScan, []string, error) {
	directory = c.Env.Resolve(directory)
	var scan *dependencyScan
	var lockfileNotes []string
	if online {
		var err error
		if scan, err = c.dependencyLookupOf(directory)(); err != nil {
			return nil, nil, err
		}
		if scan.notes != "" {
			lockfileNotes = []string{strings.TrimSuffix(scan.notes, "\n")}
		}
	} else if c.Plan.ChangedLines == nil && secfiles.HasLockfile(c.Session.FS(), system.NormalizeSlashes(directory)) {
		lockfileNotes = []string{secfiles.OfflineNote}
	}
	switch {
	case !ownProcess:
		return scan, slices.Concat(stderr, fileNotes, lockfileNotes), nil
	case scan.failed():
		return scan, slices.Concat(stderr, lockfileNotes), nil
	}
	return scan, slices.Concat(stderr, lockfileNotes, fileNotes), nil
}

// finishSecurity is FinishSecurity with the baseline rule of source-report.ts for a scan with a gap, a partly checked
// lockfile or a skipped file: a new baseline is not written from it.
func (c *Context) finishSecurity(run finish.SourceRun) finish.Outcome {
	gap := finish.IncompleteDependencyCoverage(run.Result, true)
	if skipped, _ := run.Result.Get("skippedFiles").([]any); gap == "" && len(skipped) > 0 {
		first, _ := skipped[0].(*jsv.Object)
		gap = "the scan skipped " + first.Str("file")
	}
	options := c.check.Baseline
	if gap == "" || options.WriteBaseline == nil || options.Baseline != nil {
		return c.Env.FinishSecurity(run)
	}
	run.Baseline = nil
	outcome := c.Env.FinishSecurity(run)
	outcome.Stderr = text.TerminalSafe("Cannot write the security baseline because "+gap+".") + "\n" + outcome.Stderr
	outcome.Code = invalidInputExitCode
	return outcome
}

// isDependencyChild is the `loadwise sec deps --online <directory>` child of a folder without sources.
func isDependencyChild(argv []string) bool {
	return len(argv) > 3 && argv[0] == "sec" && argv[1] == "deps"
}

// dependencyRuns is the dependency scan for that child.
func (c *Context) dependencyRuns(child *plan.Child) (map[string]*text.ChildRun, error) {
	directory := c.Env.Resolve(child.Argv[3])
	values, err := parseSourceArgv(append([]string{"sec"}, child.Argv[4:]...))
	if err != nil {
		return nil, err
	}
	settings, err := c.dependencySettings(directory, values)
	if err != nil {
		return c.failedChild([]string{"sec"}, child.Notes, childFailure{message: err.Error()})
	}
	scan, err := c.dependencyLookupOf(directory)()
	if err != nil {
		return nil, err
	}
	stderr := strings.Join(child.Notes, "\n")
	if stderr != "" {
		stderr += "\n"
	}
	stderr += scan.notes
	if scan.failed() {
		return map[string]*text.ChildRun{"sec": {Code: invalidInputExitCode, Stderr: stderr + scan.failureLines()}}, nil
	}
	outcome := c.finishDependencies(scan.report, settings, directory, values, false)
	if outcome.Failure != nil {
		message, err := baselineMessage(outcome.Failure)
		if err != nil {
			return nil, err
		}
		outcome.Stderr += failureLines(message)
		outcome.Code = invalidInputExitCode
	}
	run := &text.ChildRun{Code: outcome.Code, Stdout: outcome.Stdout, Stderr: stderr + outcome.Stderr}
	if outcome.Signals.Text {
		count := outcome.Signals.FindingCount
		run.FindingCount = &count
		run.ReviewPlaces = outcome.Signals.ReviewPlaces
	}
	return map[string]*text.ChildRun{"sec": run}, nil
}

// failureLines is what a `loadwise sec` process of its own prints for a failed lookup (the catch of bin/loadwise.ts).
func (scan *dependencyScan) failureLines() string {
	if scan.expected {
		return scan.failure + "\n"
	}
	return scan.failure + "\n" + plan.UnexpectedErrorHint() + "\n"
}

// dependencySettings are the settings of the folder whose lockfile is checked, as `sec deps` loads them.
func (c *Context) dependencySettings(directory string, values sourceValues) (*lwconfig.Settings, error) {
	check := c.Plan.Check
	if values.loadwiseConfig != "" || samePath(directory, c.Env.Resolve(check.Directory)) {
		return check.Settings, nil
	}
	return lwconfig.LoadWith(lwconfig.LoadOptions{Directory: directory, Ignore: values.ignore, Getenv: c.Getenv})
}

// finishDependencies is printResult of source-report.ts. `loadwise sec deps` names the folder as the project its ids
// are relative to; the dependency child of a check does not. A lockfile scan never proves a baseline entry stale.
func (c *Context) finishDependencies(report *jsv.Object, loaded *lwconfig.Settings, directory string, values sourceValues,
	ownProject bool) finish.Outcome {
	settings := finish.NewSettings(c.Env, c.settingsInput(loaded, values.ignore))
	format := "text"
	if values.json {
		format = "json"
	}
	includeContextual := values.includeContext
	idRoot, project := c.Env.FindProjectRoot(c.Env.Cwd), ""
	if ownProject {
		idRoot, project = c.Env.FindProjectRoot(directory), directory
	}
	return c.finishSecurity(finish.SourceRun{
		Pillar:            reportNames["sec"],
		Result:            report,
		Project:           project,
		HasProject:        ownProject,
		Settings:          settings,
		Ignore:            values.ignore,
		IncludeContextual: &includeContextual,
		MinImpact:         values.minImpact,
		FailOn:            values.failOn,
		Output: text.SourceOptions{
			Format:              format,
			IncludeContextual:   values.includeContext,
			FailOn:              values.failOn,
			Pillar:              reportNames["sec"],
			Root:                c.Env.Cwd,
			RepositoryDirectory: directory,
		},
		Baseline: c.baselineFor(baselineScan{
			checker:        "sec",
			pillar:         reportNames["sec"],
			projectRoot:    directory,
			idRoot:         idRoot,
			absoluteFileOf: func(file string) string { return c.Env.Resolve(file) },
			ignoredRules:   values.ignore,
			minImpact:      values.minImpact,
			partial:        true,
			dependencies:   true,
		}),
	})
}

var dependencyOptionNames = []lwconfig.Option{
	{Name: "help", Type: "boolean", Short: "h"},
	{Name: "online", Type: "boolean"},
	{Name: "format", Type: "string"},
	{Name: "json", Type: "boolean"},
	{Name: "include-contextual", Type: "boolean"},
	{Name: "ignore", Type: "string", Multiple: true},
	{Name: "fail-on", Type: "string"},
	{Name: "loadwise-config", Type: "string"},
	{Name: "min-impact", Type: "string"},
}

const dependencyUsage = `Usage:
  loadwise sec deps --online [directory] [--format text|json] [--json] [--all-findings] [--ignore rule-id] [--fail-on all|contract] [--min-impact low|medium|high|critical] [--baseline [file] | --write-baseline [file]]

Looks for npm-shrinkwrap.json, package-lock.json, pnpm-lock.yaml or yarn.lock at or above the directory (default: the current folder). If none exists, it uses the nearest deno.lock, bun.lock or Cargo.lock.
--online is required: it sends package names, ecosystems and versions to the OSV vulnerability database (api.osv.dev, which includes the GitHub Advisory Database). Answers are cached for 24 hours in the loadwise folder of the OS cache directory.
Development-only dependencies are contextual and reported with --all-findings (alias --include-contextual).
If all identities are skipped, the scan exits 2 and keeps its report. Baseline writes also require checking every identity in the selected inventory.
Exit codes: 0 passed, 1 findings, 2 invalid input, network failure or incomplete inventory coverage.
`

// RunDependencies runs `loadwise sec deps <Argv>`. An error is what the command throws; the result then holds what it
// printed before.
func RunDependencies(options Options) (*Result, error) {
	getenv := options.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	result := &Result{}
	argv, err := lwconfig.Preprocess(options.Argv, getenv)
	if err != nil {
		return result, err
	}
	rest, baseline, err := lwconfig.ExtractBaselineFlags(argv)
	if err != nil {
		return result, err
	}
	parsed, err := lwconfig.ParseArgs(rest, dependencyOptionNames)
	if err != nil {
		if strings.HasPrefix(err.Error(), "Unknown option '--") {
			err = lwconfig.NameUnknownOption(err, "sec deps", dependencyUsage)
		}
		return result, err
	}
	if len(parsed.Positionals) > 1 {
		return result, lwconfig.NewError("sec deps accepts at most one directory.")
	}
	values := sourceValues{failOn: "all", json: parsed.Booleans["json"], includeContext: parsed.Booleans["include-contextual"],
		ignore: parsed.Multiples["ignore"], minImpact: parsed.Strings["min-impact"], loadwiseConfig: parsed.Strings["loadwise-config"]}
	if format, given := parsed.Strings["format"]; given {
		if format != "text" && format != "json" {
			return result, lwconfig.NewError("--format must be text or json.")
		}
		values.json = values.json || format == "json"
	}
	if failOn, given := parsed.Strings["fail-on"]; given {
		values.failOn = failOn
	}
	if values.failOn != "all" && values.failOn != "contract" {
		return result, lwconfig.NewError("--fail-on must be all or contract.")
	}
	setup := newScanContext(options, getenv)
	c := setup.context
	positional := "."
	if len(parsed.Positionals) == 1 {
		positional = parsed.Positionals[0]
	}
	directory := c.Env.Resolve(positional)
	if info, err := observed.Stat(directory); err != nil || !info.IsDir() {
		return result, lwconfig.NewError("Expected a project directory.")
	}
	if parsed.Booleans["help"] {
		result.Stdout = dependencyUsage
		return result, nil
	}
	if !parsed.Booleans["online"] {
		result.Stderr = secfiles.OfflineNote + "\n"
		return result, nil
	}
	if level, given := parsed.Strings["min-impact"]; given && !slices.Contains([]string{"low", "medium", "high", "critical"}, level) {
		return result, lwconfig.NewError("--min-impact must be one of low, medium, high, critical.")
	}
	var explicit *string
	if config, given := parsed.Strings["loadwise-config"]; given {
		explicit = &config
	}
	settings, err := lwconfig.LoadWith(lwconfig.LoadOptions{Directory: directory, Explicit: explicit, Ignore: values.ignore,
		Cwd: options.Cwd, Getenv: getenv})
	if err != nil {
		return result, err
	}
	for _, note := range settings.Notes {
		result.Stderr += note + "\n"
	}
	report, printed, err := depscan.Scan(context.Background(), c.dependencyOptions(), directory)
	result.Stderr += printed
	if err != nil {
		return result, err
	}
	if baseline.Baseline != nil && baseline.WriteBaseline != nil {
		return result, lwconfig.NewError("Choose either --baseline or --write-baseline.")
	}
	format := "text"
	if values.json {
		format = "json"
	}
	c.check = &lwconfig.CheckOptions{Cwd: options.Cwd, Directory: directory, Format: format, Baseline: baseline, Settings: settings}
	c.Plan = &plan.Plan{Check: c.check}
	outcome := c.finishDependencies(report, settings, directory, values, true)
	if outcome.Failure != nil {
		message, err := baselineMessage(outcome.Failure)
		if err != nil {
			return result, err
		}
		result.Stderr += outcome.Stderr
		return result, lwconfig.NewError(message)
	}
	result.Stdout, result.Stderr, result.Code = outcome.Stdout, result.Stderr+outcome.Stderr, outcome.Code
	return result, nil
}
