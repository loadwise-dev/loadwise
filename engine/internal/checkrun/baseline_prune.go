package checkrun

// `loadwise baseline prune`: drops the baseline rows whose findings no longer occur, so the file shrinks as code is
// fixed.

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

const baselineUsage = `Usage: loadwise baseline prune [directory] [options]

Remove baseline entries that no longer match a finding. A recorded count shrinks to the findings that remain.
Run it from a full scan with the settings the baseline was written with.

Options
  --baseline <file>                 Baseline file (default: loadwise-baseline.json in the project)
  --dry-run                         Show what would be removed and leave the file unchanged
  --only <checkers> | --skip <checkers>
  --config <file>                   Use a different Loadwise configuration
  --online                          Include dependency advisories; match how the baseline was written
`

const nothingRemoved = "No baseline entries were removed."

type pruneArguments struct {
	dryRun, help bool
	file         *string
	scanArgs     []string
}

// parsePruneArguments takes the prune flags out; the rest are check's own.
func parsePruneArguments(args []string) (pruneArguments, error) {
	var parsed pruneArguments
	end := slices.Index(args, "--")
	for index := 0; index < len(args); index++ {
		argument := args[index]
		attached, hasAttached := strings.CutPrefix(argument, "--baseline=")
		switch {
		case end >= 0 && index >= end:
			parsed.scanArgs = append(parsed.scanArgs, argument)
		case argument == "--dry-run":
			parsed.dryRun = true
		case argument == "--help" || argument == "-h":
			parsed.help = true
		case argument == "--baseline" || hasAttached:
			file := attached
			if !hasAttached {
				file = ""
				if index++; index < len(args) {
					file = args[index]
				}
			}
			if file == "" || strings.HasPrefix(file, "-") {
				return parsed, lwconfig.NewUsageError("--baseline requires a file path.")
			}
			parsed.file = &file
		default:
			parsed.scanArgs = append(parsed.scanArgs, argument)
		}
	}
	return parsed, nil
}

// scanFlags drops the options that only change how check prints or records its result.
func scanFlags(args []string) []string {
	end := slices.Index(args, "--")
	var kept []string
	for index, argument := range args {
		outputOnly := argument == "--json" || argument == "--review" || argument == "--confidence" ||
			argument == "--report-unused-dismissals" || argument == "--format" || strings.HasPrefix(argument, "--format=") ||
			index > 0 && args[index-1] == "--format"
		if end >= 0 && index >= end || !outputOnly {
			kept = append(kept, argument)
		}
	}
	return kept
}

// RunBaseline runs `loadwise baseline <Argv>`. An error is what the command throws; the result then holds what it
// printed before.
func RunBaseline(options Options) (*Result, error) {
	getenv := options.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	result := &Result{}
	argv, err := lwconfig.Preprocess(options.Argv, getenv)
	if err != nil {
		return result, err
	}
	if len(argv) == 0 || argv[0] == "--help" || argv[0] == "-h" {
		result.Stdout = baselineUsage
		if len(argv) == 0 {
			result.Code = invalidInputCode
		}
		return result, nil
	}
	if argv[0] != "prune" {
		return result, lwconfig.NewUsageError(`Unknown baseline command "` + argv[0] + `". Use: loadwise baseline prune.`)
	}
	arguments, err := parsePruneArguments(argv[1:])
	if err != nil {
		return result, err
	}
	if arguments.help {
		result.Stdout = baselineUsage
		return result, nil
	}
	check, err := lwconfig.ParseCheckArgs(arguments.scanArgs, options.Cwd, getenv)
	if err != nil {
		return result, err
	}
	for _, note := range check.Notes {
		result.Stderr += note + "\n"
	}
	if err := lwconfig.RequireFullScan(&check.Values, "baseline prune"); err != nil {
		return result, err
	}
	// An ignored rule or a write-baseline would make live entries look stale.
	if len(check.Values.Ignore) > 0 || check.Baseline.Baseline != nil || check.Baseline.WriteBaseline != nil {
		return result, lwconfig.NewUsageError("baseline prune takes no --ignore, --write-baseline; name the file with --baseline <file>.")
	}
	setup := newScanContext(options, getenv)
	c := setup.context
	c.check = check
	// A scan that exits cleanly can still leave sources unchecked; their entries would look stale.
	gap, err := c.sourceCoverageGap()
	if err != nil {
		return result, lwconfig.NewError(err.Error())
	}
	if gap != "" {
		return result, lwconfig.NewError("Cannot prune the baseline because " + gap + ". " + nothingRemoved)
	}
	runs, err := c.scanForPrune(result, arguments.scanArgs)
	if err != nil {
		return result, err
	}
	reports, err := pruneReports(check.Selected, runs)
	if err != nil {
		return result, err
	}
	c.pruneReportsFromBaseline(result, arguments, reports)
	return result, nil
}

// scanForPrune scans with the hidden contextual findings, so a baseline that recorded them keeps those rows. It prints
// check's own notes, without those a checker that does not apply carries in its run.
func (c *Context) scanForPrune(result *Result, scanArgs []string) ([]checkerRun, error) {
	argv := append([]string{"check", "--runs", "--json", "--include-contextual"}, scanFlags(scanArgs)...)
	options := c.Options
	options.Argv = argv
	scanned, err := Run(options)
	failed := func(stderr string) error {
		return lwconfig.NewUsageError(strings.TrimSuffix(strings.TrimSuffix(stderr, "\n"), "\r"))
	}
	var planned *plan.Error
	switch {
	case errors.As(err, &planned):
		return nil, failed(planned.Stderr())
	case err != nil:
		stderr, request := UnexpectedFailure(err, argv, c.Getenv)
		request.Send(c.Getenv)
		return nil, failed(stderr)
	}
	scanned.Launcher.Send(c.Getenv)
	if scanned.Code != 0 {
		return nil, failed(scanned.Stderr)
	}
	var report runsReport
	if err := json.Unmarshal([]byte(scanned.Stdout), &report); err != nil {
		return nil, lwconfig.NewError("Loadwise's scan engine returned an unreadable answer for the baseline scan.")
	}
	carried := map[string]bool{}
	for _, run := range report.Runs {
		if run.NotApplicable != "" {
			for _, line := range strings.Split(run.Stderr, "\n") {
				carried[line] = true
			}
		}
	}
	for _, note := range report.Notes {
		if !carried[note] {
			result.Stderr += text.TerminalSafe(note + "\n")
		}
	}
	return report.Runs, nil
}

type prunedReport struct {
	checker text.Checker
	report  *jsv.Object
}

// pruneReports validates every checker's report before anything is written.
func pruneReports(selected []string, runs []checkerRun) ([]prunedReport, error) {
	var reports []prunedReport
	for _, checker := range checkers(selected) {
		var run *text.ChildRun
		if index := slices.IndexFunc(runs, func(run checkerRun) bool { return run.Checker == checker.Name }); index >= 0 {
			found := runs[index]
			run = &text.ChildRun{Code: found.Code, Stdout: found.Stdout, Stderr: found.Stderr, NotApplicable: found.NotApplicable}
		}
		if run != nil && run.NotApplicable != "" {
			continue
		}
		if run != nil && run.Code != 0 && run.Code != thresholdMetCode {
			return nil, lwconfig.NewError("The " + checker.Title + " scan did not complete (exit code " +
				jskit.NumberToString(float64(run.Code)) + "). " + nothingRemoved)
		}
		report, _ := parsedReport(run)
		if report == nil {
			return nil, lwconfig.NewError("Cannot prune the baseline: the " + checker.Title + " checker produced no report.")
		}
		if gap := skippedDependencyGap(report); gap != "" {
			return nil, lwconfig.NewError("Cannot prune the baseline because " + gap + ". " + nothingRemoved)
		}
		reports = append(reports, prunedReport{checker, report})
	}
	return reports, nil
}

// skippedDependencyGap says why dependency rows of identities an online scan could not check would look stale, or "".
func skippedDependencyGap(report *jsv.Object) string {
	coverage := report.Object("dependencyCoverage")
	if coverage == nil {
		return ""
	}
	if _, counted := coverage.Number("skippedIdentities"); !counted {
		return ""
	}
	return finish.IncompleteDependencyCoverage(report, true)
}

type pruned struct {
	entries  int
	findings float64
}

func (c *Context) pruneReportsFromBaseline(result *Result, arguments pruneArguments, reports []prunedReport) {
	directory := c.check.Directory
	var failures []string
	for _, found := range reports {
		root := c.Options.Cwd
		if found.checker.Name == maintCommand {
			root = directory
		}
		file := filepath.Join(c.Env.Resolve(directory), defaultBaselineFileName)
		if arguments.file != nil {
			file = c.Env.Resolve(*arguments.file)
		}
		removed, err := c.pruneBaseline(file, found, root, arguments.dryRun)
		if err != nil {
			if !slices.Contains(failures, err.Error()) {
				failures = append(failures, err.Error())
			}
			continue
		}
		result.Stdout += found.checker.Title + ": " + c.pruneSummary(arguments.dryRun, file, removed) + "\n"
	}
	for _, failure := range failures {
		result.Stderr += text.TerminalSafe(failure) + "\n"
	}
	if len(failures) > 0 {
		result.Code = invalidInputCode
	}
}

func (c *Context) pruneSummary(dryRun bool, file string, removed pruned) string {
	shown := c.Env.Path.Relative(c.Env.Cwd, c.Env.Cwd, file)
	if shown == "" {
		shown = file
	}
	target := text.TerminalSafe(shown)
	if removed.findings == 0 {
		return "No stale entries in " + target + "."
	}
	noun, rows, verb := "findings", "entries", "Removed"
	if removed.findings == 1 {
		noun = "finding"
	}
	if removed.entries == 1 {
		rows = "entry"
	}
	if dryRun {
		verb = "Would remove"
	}
	return verb + " " + jskit.NumberToString(removed.findings) + " stale baseline " + noun + " (" +
		jskit.NumberToString(float64(removed.entries)) + " " + rows + ") from " + target + "."
}

const dependencyRuleID = "dependency-known-vulnerability"

// neverSent counts the packages a dependency scan keeps from the service on purpose.
func neverSent(report *jsv.Object) int {
	coverage := report.Object("dependencyCoverage")
	if coverage == nil {
		return 0
	}
	count, _ := coverage.Number("skippedOnPurpose")
	return int(count)
}

// pruneBaseline removes one pillar's recorded findings that the scan no longer reports; with dryRun the file is left
// alone. The scan must have read every file, or a skipped file's entries would look stale.
func (c *Context) pruneBaseline(file string, found prunedReport, root string, dryRun bool) (pruned, error) {
	pillar := found.checker.JSONKey
	if skipped, _ := found.report.Get("skippedFiles").([]any); len(skipped) > 0 {
		first, _ := skipped[0].(*jsv.Object)
		return pruned{}, errors.New("Cannot prune the " + pillar + " baseline because the scan skipped " + first.Str("file") +
			". Resolve skipped files and retry.")
	}
	var findings []*jsv.Object
	items, _ := found.report.Array("findings")
	for _, item := range items {
		findings = append(findings, item.(*jsv.Object))
	}
	scan := baselineScan{
		checker: found.checker.Name, pillar: pillar, projectRoot: c.check.Directory, idRoot: root,
		absoluteFileOf: func(name string) string { return c.Env.Resolve(root, name) },
		scannedPaths:   []string{c.Env.Resolve(c.check.Directory)},
		dependencies:   c.check.Values.Online,
		neverSent:      neverSent(found.report),
	}
	isOutsideScan, err := c.outsideScan(file, scan)
	if err != nil {
		return pruned{}, err
	}
	var removed pruned
	prune := func(document *jsv.Object) (*jsv.Object, error) {
		if document == nil {
			return nil, &baselineError{"Baseline not found: " + file + ". Create it with --write-baseline."}
		}
		updated, counts := c.prunedBaseline(document, file, scan, findings, isOutsideScan)
		removed = counts
		return updated, nil
	}
	if !dryRun {
		return removed, refreshBaseline(file, prune)
	}
	document, err := readBaseline(file, file)
	if err != nil {
		return removed, err
	}
	_, err = prune(document)
	return removed, err
}

// prunedBaseline keeps each recorded row only for as many findings as still match it. Rows of rules another pillar owns
// and rows outside a scan of a narrower folder than the baseline's are not this scan's to judge.
func (c *Context) prunedBaseline(document *jsv.Object, file string, scan baselineScan, findings []*jsv.Object,
	isOutsideScan func(baselineKey) bool) (*jsv.Object, pruned) {
	var removed pruned
	section := document.Object("pillars").Object(scan.pillar)
	if section == nil || !section.Has("findings") {
		return document, removed
	}
	fresh, remaining := matchBaseline(document, scan.pillar, findings, c.findingKeys(file, scan, findings))
	_, claims := c.claimRenamed(file, scan, document, fresh, remaining)
	kept := []any{}
	for _, entry := range sectionEntries(document, scan.pillar) {
		key := entryKey(entry)
		// A row does not name its package, so no dependency row is judged while some packages are never looked up.
		unjudged := scan.neverSent > 0 && entry.Str("ruleId") == dependencyRuleID
		if owner := lwconfig.PillarOfRule(entry.Str("ruleId")); unjudged || owner != "" && owner != scan.pillar || isOutsideScan(key) {
			kept = append(kept, entry)
			continue
		}
		unclaimed := remaining[key.text()]
		count, _ := entry.Number("count")
		// A malformed count never matches anything, so the whole row is stale.
		valid := count == math.Trunc(count) && count > 0 && !math.IsInf(count, 0)
		dropped := math.Max(count, 0)
		if valid {
			dropped = math.Min(count, unclaimed)
			remaining[key.text()] = unclaimed - dropped
			if dropped == 0 {
				kept = append(kept, entry)
				continue
			}
		}
		removed.entries++
		removed.findings += dropped
		if valid && dropped < count {
			shrunk := entry.Clone()
			shrunk.Set("count", count-dropped)
			kept = append(kept, shrunk)
		}
	}
	// A baseline left as it is keeps comparing from the commit that holds it, where the old paths still resolve.
	if removed.findings > 0 {
		kept = movedEntries(kept, claims)
	}
	updatedSection := section.Clone()
	updatedSection.Set("findings", kept)
	pillars := document.Object("pillars").Clone()
	pillars.Set(scan.pillar, updatedSection)
	updated := document.Clone()
	updated.Set("pillars", pillars)
	return updated, removed
}
