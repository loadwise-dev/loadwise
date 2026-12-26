package checkrun

// --online: the lockfile and OSV code stays in TypeScript (lib/security/deps), run by a small Node helper beside the
// scan. Its report joins the security report before ids, filters, baseline and exit code.

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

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

// dependencyHelperVariable holds the launcher's command for lib/security/deps/report-helper.js, as a JSON array.
const dependencyHelperVariable = "LOADWISE_DEPENDENCY_HELPER"

// Match the launcher's per-stream child output limit.
const dependencyOutputLimit = 64 << 20

// Keep draining after the limit so the helper cannot block on a full pipe.
type dependencyOutput struct {
	content  strings.Builder
	limit    int
	overflow bool
}

func (output *dependencyOutput) Write(chunk []byte) (int, error) {
	room := output.limit - output.content.Len()
	if len(chunk) > room {
		output.overflow = true
	}
	output.content.Write(chunk[:min(len(chunk), room)])
	return len(chunk), nil
}

// dependencyScan is what the helper answered for a folder.
type dependencyScan struct {
	// report is scanDependencies' result; nil when the lookup failed with failure.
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

func (c *Context) startDependencyLookup(directory string) dependencyLookup {
	// A lookup that cannot run fails the security checker, as a lookup that throws does.
	failed := func(err error) dependencyLookup {
		scan := c.failedLookup(err, "")
		return func() (*dependencyScan, error) { return scan, nil }
	}
	var command []string
	if err := json.Unmarshal([]byte(c.Getenv(dependencyHelperVariable)), &command); err != nil || len(command) == 0 {
		return failed(errors.New("the launcher named no lookup command in " + dependencyHelperVariable))
	}
	// The helper asks the network, so this check's result is never stored for replay (internal/replay).
	observed.Taint("the dependency helper ran")
	ctx := c.lookupContext
	if ctx == nil {
		// Standalone checkers have no shared check deadline.
		ctx = context.Background()
	}
	helper := exec.CommandContext(ctx, command[0], append(command[1:], directory)...)
	// A descendant may keep the output pipes open after the helper exits.
	helper.WaitDelay = time.Second
	helper.Dir = c.Options.Cwd
	system.HideWindow(helper)
	stdout := dependencyOutput{limit: dependencyOutputLimit}
	stderr := dependencyOutput{limit: dependencyOutputLimit}
	helper.Stdout, helper.Stderr = &stdout, &stderr
	// The helper exits when this pipe closes, which the system does however this process ends.
	if _, err := helper.StdinPipe(); err != nil {
		return failed(err)
	}
	if err := helper.Start(); err != nil {
		return failed(err)
	}
	var (
		scan *dependencyScan
		done = make(chan struct{})
	)
	go func() {
		defer close(done)
		err := helper.Wait()
		if stdout.overflow || stderr.overflow {
			err = errors.New("the helper exceeded its output limit")
		}
		if err == nil {
			scan, err = parseDependencyScan(stdout.content.String())
		}
		if err != nil {
			scan = c.failedLookup(err, stderr.content.String())
			return
		}
		scan.notes = stderr.content.String()
		c.reportLookupCrash(scan)
	}()
	return func() (*dependencyScan, error) {
		<-done
		return scan, nil
	}
}

// failedLookup is a lookup whose helper gave no answer.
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

func parseDependencyScan(stdout string) (*dependencyScan, error) {
	parsed, err := jsv.Parse(stdout)
	answer, isObject := parsed.(*jsv.Object)
	if err != nil || !isObject {
		return nil, errors.New("its answer does not parse")
	}
	if report, ok := answer.Get("report").(*jsv.Object); ok {
		return &dependencyScan{report: report}, nil
	}
	return &dependencyScan{failure: answer.Str("error"), expected: answer.Get("expected") == true}, nil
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

// dependencyRuns is main of lib/security/deps/cli.ts for that child.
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
	outcome := c.finishDependencies(scan.report, settings, directory, values)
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

// finishDependencies is printResult of source-report.ts with the values `sec deps` gives it: no project, so ids are
// relative to the folder check runs in, and a lockfile scan never proves a baseline entry stale.
func (c *Context) finishDependencies(report *jsv.Object, loaded *lwconfig.Settings, directory string, values sourceValues) finish.Outcome {
	settings := finish.NewSettings(c.Env, c.settingsInput(loaded, values.ignore))
	format := "text"
	if values.json {
		format = "json"
	}
	includeContextual := values.includeContext
	return c.finishSecurity(finish.SourceRun{
		Pillar:            reportNames["sec"],
		Result:            report,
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
			idRoot:         c.Env.FindProjectRoot(c.Env.Cwd),
			absoluteFileOf: func(file string) string { return c.Env.Resolve(file) },
			ignoredRules:   values.ignore,
			minImpact:      values.minImpact,
			partial:        true,
		}),
	})
}
