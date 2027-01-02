package checkrun

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/changes"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/contracts"
	"github.com/loadwise-dev/loadwise/engine/internal/secfiles"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// reportNames is reportNames of lib/shared/reporting/checker-names.ts for the source checkers.
var reportNames = map[string]string{"perf": "performance", "rel": "reliability", "sec": "security", "a11y": "accessibility"}

const taintLimitsNoteKey = "taint-limits"

// sourceRuns is the source child from its finished scan to what the parent receives, one run per checker of it,
// keyed by checker name (perf, rel, sec, a11y). Two or more checkers are checkWithPillars of cli-scan.ts and the
// envelope runSharedSourceCheck of pillars.ts splits, the child's stderr and fix signal going with its first report;
// one checker is a plain `loadwise perf`, `rel` (runCodeCheck of cli-scan.ts) or `sec` (security/cli.ts).
func (c *Context) sourceRuns(child *plan.Child) (map[string]*text.ChildRun, error) {
	scan := child.Source
	// A change without source files, such as a renamed file or a contract document, scans nothing.
	if scope := c.Plan.ChangedLines; scope != nil && scope.Source != nil && scope.SourceEmpty && !c.onlineSecurity(scan.Source.Commands) {
		runs := map[string]*text.ChildRun{}
		for _, command := range scan.Source.Commands {
			runs[command] = c.emptySourceRun()
		}
		return runs, nil
	}
	// Node's child then prints no report, and its parent fails every checker of it.
	if failure := scan.Failure; failure != nil {
		return c.failedChild(scan.Source.Commands, child.Notes, childFailure{message: failure.Message, internal: failure.Internal})
	}
	commands := scan.Source.Commands
	shared := len(commands) > 1
	securityAlone := !shared && commands[0] == "sec"
	values, err := parseSourceArgv(child.Argv)
	if err != nil {
		return nil, err
	}
	stderr := slices.Clone(child.Notes)
	noteOnce := func(key, line string) {
		if !scan.NoteKeys[key] {
			scan.NoteKeys[key] = true
			stderr = append(stderr, line)
		}
	}
	withSecurity := slices.Contains(commands, "sec")
	var taintCoverage *jsv.Object
	if withSecurity {
		if message := taintLimitMessage(scan.Taint); message != "" {
			noteOnce(taintLimitsNoteKey, message)
			taintCoverage = jsv.NewObject()
			taintCoverage.Set("status", "incomplete")
			taintCoverage.Set("callDepth", float64(scan.Taint.CallDepth))
			taintCoverage.Set("helperSize", float64(scan.Taint.HelperSize))
			taintCoverage.Set("callSiteCap", float64(scan.Taint.CallSiteCap))
		}
	}
	result, err := scanResult(scan)
	if err != nil {
		return nil, err
	}
	result.Set("engine", "go")
	project := values.project
	workspace := scan.Source.Workspace
	if workspace != nil {
		project = c.Env.Path.RelativePosix(c.Env.Cwd, c.Env.Cwd, workspace.Directory)
		if project == "" {
			project = "."
		}
	}
	namesFiles := c.check.Standalone != nil && c.check.Standalone.NamedFiles
	var schemaSkipped []model.SkippedFile
	if !securityAlone && !namesFiles &&
		slices.ContainsFunc(commands, func(command string) bool { return command != "a11y" }) {
		roots := c.schemaRoots(project, workspace)
		schemaScan := scan.SchemaFindings
		if schemaScan == nil {
			schemaScan = func() ([]*rule.Finding, []model.SkippedFile, error) { return c.prismaSchemaFindings(roots) }
		}
		var schemaFindings []*rule.Finding
		if err := c.guard(func() (err error) {
			schemaFindings, schemaSkipped, err = schemaScan()
			return err
		}); err != nil {
			skipped := model.SkippedFile{File: project, Reason: "Internal error: " + err.Error()}
			appendSkippedFiles(result, skippedFileValues([]model.SkippedFile{skipped}))
			stderr = append(stderr, text.TerminalSafe("Note: the Prisma schema checks of "+project+" failed ("+err.Error()+"). Skipped them."))
			stderr = append(stderr, strings.TrimSuffix(c.contained(), "\n"))
		}
		if err := appendRuleFindings(result, schemaFindings); err != nil {
			return nil, err
		}
	}
	// `loadwise sec` records its taint coverage on the scan, ahead of the packages; the shared child on its report.
	if securityAlone && taintCoverage != nil {
		result.Set("taintCoverage", taintCoverage)
		taintCoverage = nil
	}
	// A single perf or rel report lists packages only when there are several.
	if workspace != nil && (shared || securityAlone || len(workspace.Packages) > 1) {
		packages := make([]any, len(workspace.Packages))
		for index, directory := range workspace.Packages {
			entry := jsv.NewObject()
			entry.Set("name", directory.Name)
			entry.Set("directory", directory.Directory)
			packages[index] = entry
		}
		result.Set("packages", packages)
	}
	var securityFiles secfiles.Result
	var dependencies *dependencyScan
	if withSecurity {
		var found secfiles.Result
		if err := c.guard(func() (err error) {
			found, err = scan.SecurityFiles()
			return err
		}); err != nil {
			reason := "Internal error: " + err.Error()
			found = secfiles.Result{SkippedFiles: []model.SkippedFile{{File: project, Reason: reason}}}
			stderr = append(stderr, text.TerminalSafe("Note: the security checks of the project files failed ("+err.Error()+"). Skipped them."))
			stderr = append(stderr, strings.TrimSuffix(c.contained(), "\n"))
		}
		securityFiles = found
		if dependencies, stderr, err = c.addSecurityNotes(stderr, found.Stderr, scan.Source.Directory, values.online, securityAlone); err != nil {
			return nil, err
		}
	}

	if len(scan.Defects) > 0 {
		stderr = append(stderr, strings.TrimSuffix(c.contained(), "\n"))
	}

	reports := make([]*jsv.Object, len(commands))
	reportNotes := make([][]string, len(commands))
	// failed are the checkers whose report could not be made; the others are reported.
	failed := make([]error, len(commands))
	copies := c.copyJudge(scan)
	for index, command := range commands {
		var report *jsv.Object
		var notes []string
		if failed[index] = c.guard(func() (err error) {
			report, notes, err = c.pillarReport(scan, result, command, taintCoverage, securityFiles)
			// The security checker reports what a project ships, wherever it came from.
			if err == nil && command != "sec" {
				c.markCopies(copies, scan.Source.Directory, report)
			}
			return err
		}); failed[index] != nil {
			continue
		}
		if command == "perf" && len(schemaSkipped) > 0 {
			appendSkippedFiles(report, skippedFileValues(schemaSkipped))
			for _, skipped := range schemaSkipped {
				notes = append(notes, text.TerminalSafe("Note: "+skipped.File+": "+skipped.Reason))
			}
		}
		if command == "sec" {
			notes = append(notes, dependencies.addTo(report, securityAlone)...)
		}
		reports[index], reportNotes[index] = report, notes
	}
	if !shared && !withSecurity {
		if note := emptyIgnoredNote(scan.Settings, reports[0]); note != "" {
			stderr = append(stderr, note)
		}
	}
	readOnly := workspace != nil && workspace.ReadOnly
	outcomes := make([]finish.Outcome, len(commands))
	var group sync.WaitGroup
	for index, command := range commands {
		if failed[index] != nil {
			continue
		}
		if command == "sec" && dependencies.failed() {
			outcomes[index] = finish.Outcome{Code: invalidInputExitCode}
			continue
		}
		group.Go(func() {
			failed[index] = c.guard(func() error {
				if c.Options.finishing != nil {
					c.Options.finishing(command)
				}
				fixCommand := ""
				switch {
				case readOnly:
				case c.standalone != nil:
					fixCommand = c.standalone.fixCommand(command, project)
				default:
					fixCommand = c.fixAllCommand(command, project, values)
				}
				outcomes[index] = c.finishPillar(pillarReport{
					command: command, report: reports[index], project: project, scan: scan, fixCommand: fixCommand,
				}, values)
				return nil
			})
		})
	}
	group.Wait()

	runs := map[string]*text.ChildRun{}
	var childStderr, failures strings.Builder
	for _, line := range stderr {
		childStderr.WriteString(line + "\n")
	}
	hasAutomaticFixes := false
	rethrown := ""
	for index, command := range commands {
		outcome := outcomes[index]
		run := &text.ChildRun{}
		runs[command] = run
		noteStart := childStderr.Len()
		for _, line := range reportNotes[index] {
			childStderr.WriteString(line + "\n")
		}
		childStderr.WriteString(outcome.Stderr)
		if shared && c.Plan.Check.Values.Review {
			// Shared scan notices stay with the first checker, once.
			if index == 0 {
				noteStart = 0
			}
			ownNotes := childStderr.String()[noteStart:]
			run.ReviewStderr = &ownNotes
		}
		writeFailure := func(message string) {
			failures.WriteString(message)
			if run.ReviewStderr != nil {
				*run.ReviewStderr += message
			}
		}
		message, defect := "", failed[index]
		// Only migration and database rules lack a Go builder, and check reports neither.
		if defect == nil && len(outcome.Fallback) > 0 {
			defect = fmt.Errorf("no fix builder for %s", strings.Join(outcome.Fallback, ", "))
		}
		if defect == nil && outcome.Failure != nil {
			message, defect = baselineMessage(outcome.Failure)
		}
		if defect != nil {
			// The checker has no report; the others keep theirs.
			defectMessage := childFailureOf(defect).message
			run.Code = invalidInputExitCode
			writeFailure(text.TerminalSafe("The "+reportNames[command]+" checker failed: "+defectMessage) + "\n" + c.contained())
			continue
		}
		switch {
		case outcome.Failure == nil:
		// A mistake of the user stops every checker alike, so it is told as it is, once (dedupeCompilerNotes).
		case !shared || lwconfig.IsUserMistake(message):
			writeFailure(failureLines(message))
		default:
			writeFailure(text.TerminalSafe("The "+reportNames[command]+" checker failed: "+message) + "\n")
			// The shared child rethrows the first failure it did not expect, after every report.
			if rethrown == "" {
				rethrown = sharedFailureRethrow(message, run.ReviewStderr)
			}
		}
		code := outcome.Code
		if skipped, _ := reports[index].Get("skippedFiles").([]any); len(skipped) > 0 {
			code = invalidInputExitCode
		}
		leftOut := scan.Source.ScriptsLeftOut
		if command == "a11y" {
			leftOut = scan.Source.ComponentsLeftOut
		}
		run.Code, run.Stdout, run.ScriptsLeftOut = code, outcome.Stdout, leftOut
		if outcome.Signals.Text {
			count := outcome.Signals.FindingCount
			run.FindingCount = &count
			run.ReviewPlaces = outcome.Signals.ReviewPlaces
			hasAutomaticFixes = hasAutomaticFixes || outcome.Signals.HasAutomaticFixes
		}
	}
	first := runs[commands[0]]
	// The reports fail in a later turn of Node's event loop, after every report has printed its notes.
	childStderr.WriteString(failures.String() + rethrown)
	for _, line := range scan.ExitNotes {
		childStderr.WriteString(line + "\n")
		if first.ReviewStderr != nil {
			*first.ReviewStderr += line + "\n"
		}
	}
	first.Stderr = childStderr.String()
	first.HasAutomaticFixes = hasAutomaticFixes
	return runs, nil
}

// The review already has the checker-labelled failure. Only the CLI repeats
// the message when it rethrows the error.
func sharedFailureRethrow(message string, reviewStderr *string) string {
	if isExpectedCheckerError(message) {
		return ""
	}
	if reviewStderr != nil {
		*reviewStderr += unexpectedErrorNote + "\n"
	}
	return failureLines(message)
}

// contractRun is what follows the contract comparison: the report `rel contracts` prints for the folder, with paths
// from the folder check runs in.
func (c *Context) contractRun(compared *contracts.Report, ref, directory string, values sourceValues) (*text.ChildRun, error) {
	var converted []*jsv.Object
	root := c.Env.Resolve(directory)
	for _, found := range compared.Findings {
		finding, err := finish.FromRule(found)
		if err != nil {
			return nil, internalFailure("rel", "a contract finding does not convert: %w", err)
		}
		// Removals point at a line of the base version.
		if side := finding.Str("side"); side == "old" {
			finding.Set("message", fmt.Sprintf("%s (removed; line %s is in the version at %s)",
				finding.Str("message"), finish.JSString(finding.Get("line")), ref))
		}
		finding.Delete("side")
		finding.Set("file", c.Env.Resolve(root, finding.Str("file")))
		converted = append(converted, finding)
	}
	c.Env.AssignSourceIDs(converted, c.Env.FindProjectRoot(root))
	for _, finding := range converted {
		finding.Set("file", c.Env.RelativePosix(c.Env.Cwd, finding.Str("file")))
	}
	settings := finish.NewSettings(c.Env, c.settingsInput(c.Plan.Check.Settings, values.ignore))
	findings := settings.Apply(converted, c.Env.Cwd)
	findings = finish.FilterMinImpact(finish.AnnotateImpact(findings, data.Get().Rules.Pillars["reliability"].ImpactByRule), values.minImpact)

	run := &text.ChildRun{}
	var stderr strings.Builder
	for _, line := range compared.Stderr {
		stderr.WriteString(line + "\n")
	}
	run.Stderr = stderr.String()
	switch {
	case compared.Incomplete:
		run.Code = invalidInputExitCode
	case settings.ExitCount(findings, nil, nil) > 0:
		run.Code = 1
	}
	count := len(findings)
	run.FindingCount = &count
	if values.json {
		report := jsv.NewObject()
		report.Set("scannedFiles", float64(compared.ScannedFiles))
		items := make([]any, len(findings))
		for index, finding := range findings {
			items[index] = finding
		}
		report.Set("findings", items)
		if compared.Incomplete {
			report.Set("incomplete", true)
		}
		run.Stdout = jsv.MustStringify(report, 2) + "\n"
		return run, nil
	}
	var stdout strings.Builder
	for _, finding := range findings {
		line := fmt.Sprintf("%s:%s:%s %s %s", finding.Str("file"), finish.JSString(finding.Get("line")),
			finish.JSString(finding.Get("column")), text.FindingLabel(finding), finding.Str("message"))
		stdout.WriteString(text.TerminalSafe(line) + "\n")
	}
	fmt.Fprintf(&stdout, "%d file(s) compared, %d breaking change(s).\n", compared.ScannedFiles, len(findings))
	if note := settings.WarningNote(findings); note != "" {
		stdout.WriteString(note + "\n")
	}
	run.Stdout = stdout.String()
	return run, nil
}

// mergeContractRun is mergeContractReport of lib/shared/reporting/pillars.ts.
func mergeContractRun(source, compared *text.ChildRun, isJSON bool) (*text.ChildRun, error) {
	merged := *source
	merged.Code = max(source.Code, compared.Code)
	if source.Code == invalidInputExitCode || compared.Code == invalidInputExitCode {
		merged.Code = invalidInputExitCode
	}
	appendContractNotes(&merged, compared.Stderr)
	// A comparison that failed has no report to merge.
	if compared.Code == invalidInputExitCode && jskit.Trim(compared.Stdout) == "" {
		return &merged, nil
	}
	count := 0
	if source.FindingCount != nil {
		count = *source.FindingCount
	}
	if !isJSON {
		count += *compared.FindingCount
		merged.Stdout = source.Stdout + compared.Stdout
		merged.FindingCount = &count
		return &merged, nil
	}
	reports := make([]*jsv.Object, 2)
	for index, stdout := range []string{source.Stdout, compared.Stdout} {
		// A checker that failed, for example without its baseline file, prints no report.
		if jskit.Trim(stdout) == "" {
			stdout = `{"findings":[]}`
		}
		parsed, err := jsv.Parse(stdout)
		report, isObject := parsed.(*jsv.Object)
		if err != nil || !isObject {
			return nil, internalFailure("rel", "its report does not parse")
		}
		reports[index] = report
	}
	sourceFindings, _ := reports[0].Get("findings").([]any)
	contractFindings, _ := reports[1].Get("findings").([]any)
	findings := slices.Concat(sourceFindings, contractFindings)
	reports[0].Set("findings", findings)
	if reports[1].Get("incomplete") == true {
		reports[0].Set("incomplete", true)
	}
	count = len(findings)
	merged.FindingCount = &count
	merged.Stdout = jsv.MustStringify(reports[0], 0)
	return &merged, nil
}

// invalidInputExitCode is the exit code for input a command cannot use.
const invalidInputExitCode = 2

// sourceValues are the options of the source child's command line this port reads.
type sourceValues struct {
	project        string
	loadwiseConfig string
	json           bool
	includeContext bool
	failOn         string
	minImpact      string
	ignore         []string
	workspace      []string
	skipHidden     bool
	online         bool
	staged         bool
	changedSince   string
}

// parseSourceArgv reads the child's command line as checkers.ts builds it (sharedArgs and pillarFlags of check.ts);
// any other option is an internal failure.
func parseSourceArgv(argv []string) (sourceValues, error) {
	values := sourceValues{failOn: "all"}
	if len(argv) == 0 {
		return values, errors.New("A source checker has no command.")
	}
	for index := 1; index < len(argv); index++ {
		argument := argv[index]
		name, inline, hasInline := strings.Cut(argument, "=")
		value := func() string {
			if hasInline {
				return inline
			}
			index++
			if index < len(argv) {
				return argv[index]
			}
			return ""
		}
		switch name {
		case "-p":
			values.project = value()
		case "--with":
			value()
		case "--workspace":
			values.workspace = append(values.workspace, value())
		case "--loadwise-config":
			values.loadwiseConfig = value()
		case "--fail-on":
			values.failOn = value()
		case "--min-impact":
			values.minImpact = value()
		case "--ignore":
			values.ignore = append(values.ignore, value())
		case "--json":
			values.json = true
		case "--include-contextual":
			values.includeContext = true
		case "--skip-hidden-rules":
			values.skipHidden = true
		case "--baseline":
			value()
		case "--online":
			values.online = true
		case "--staged":
			values.staged = true
		case "--changed-since":
			values.changedSince = value()
		default:
			return values, internalFailure(argv[0], "unknown option %s", name)
		}
	}
	return values, nil
}

func samePath(left, right string) bool {
	return strings.EqualFold(strings.TrimRight(left, `\/`), strings.TrimRight(right, `\/`))
}

// taintLimitMessage is the note for reached taint analysis limits; "" when no limit was reached.
func taintLimitMessage(totals plan.TaintTotals) string {
	plural := func(count int) string {
		if count == 1 {
			return ""
		}
		return "s"
	}
	var details []string
	if count := totals.CallDepth; count > 0 {
		details = append(details, fmt.Sprintf("stopped at the call-chain depth limit %d time%s", count, plural(count)))
	}
	if count := totals.HelperSize; count > 0 {
		details = append(details, fmt.Sprintf("skipped %d helper function%s too long to summarize", count, plural(count)))
	}
	if count := totals.CallSiteCap; count > 0 {
		details = append(details, fmt.Sprintf("capped the call sites examined for %d function%s", count, plural(count)))
	}
	if len(details) == 0 {
		return ""
	}
	return "Note: taint analysis " + strings.Join(details, ", ") + "; findings through deeper call chains or larger helpers may be missing."
}

// scanResult is the ScanResult analyzeCliSources returns for the scan (scanSources of projects.ts), or the empty
// result of a child that skips the program.
func scanResult(scan *plan.SourceScan) (*jsv.Object, error) {
	result := jsv.NewObject()
	if scan.Skipped {
		result.Set("scannedFiles", float64(0))
		result.Set("findings", []any{})
		return result, nil
	}
	result.Set("scannedFiles", float64(scan.ScannedFiles))
	if coverage := scan.StandaloneCoverage; coverage != nil {
		result.Set("standaloneCoverage", standaloneCoverageObject(coverage))
	}
	result.Set("findings", []any{})
	if err := appendRuleFindings(result, scan.Findings); err != nil {
		return nil, err
	}
	if len(scan.SkippedFiles) > 0 {
		result.Set("skippedFiles", skippedFileValues(scan.SkippedFiles))
	}
	if len(scan.BatchedConfigs) > 0 {
		batched := make([]any, len(scan.BatchedConfigs))
		for index, config := range scan.BatchedConfigs {
			entry := jsv.NewObject()
			entry.Set("config", config.Config)
			entry.Set("batches", float64(config.Batches))
			batched[index] = entry
		}
		result.Set("batchedConfigs", batched)
	}
	return result, nil
}

func standaloneCoverageObject(coverage *model.StandaloneCoverage) *jsv.Object {
	object := jsv.NewObject()
	object.Set("checked", float64(coverage.Checked))
	object.Set("skipped", float64(coverage.Skipped))
	object.Set("excluded", float64(coverage.Excluded))
	return object
}

func skippedFileValues(files []model.SkippedFile) []any {
	values := make([]any, len(files))
	for index, file := range files {
		entry := jsv.NewObject()
		entry.Set("file", file.File)
		entry.Set("reason", file.Reason)
		values[index] = entry
	}
	return values
}

// appendRuleFindings pushes engine findings onto result.findings.
func appendRuleFindings(result *jsv.Object, findings []*rule.Finding) error {
	items, _ := result.Get("findings").([]any)
	for _, finding := range findings {
		converted, err := finish.FromRule(finding)
		if err != nil {
			return fmt.Errorf("A finding does not convert: %w", err)
		}
		items = append(items, converted)
	}
	result.Set("findings", items)
	return nil
}

// pillarOfFinding is pillarOfFinding of source-pillars.ts.
func pillarOfFinding(finding *jsv.Object) string {
	if pillar, ok := finding.Get("pillar").(string); ok {
		return pillar
	}
	if pillar := lwconfig.PillarOfRule(finding.Str("ruleId")); pillar != "" {
		return pillar
	}
	return "performance"
}

// emptyIgnoredNote is noteEmptyIgnoredScan of scan-outcome.ts, which only a single perf or rel child runs.
func emptyIgnoredNote(settings *lwconfig.Settings, report *jsv.Object) string {
	if report == nil || !settings.HasIgnore() {
		return ""
	}
	if skipped, _ := report.Get("skippedFiles").([]any); len(skipped) != 0 {
		return ""
	}
	if scanned, _ := report.Get("scannedFiles").(float64); scanned != 0 {
		return ""
	}
	return fmt.Sprintf(`Note: every source file matches "ignore" in %s; no files were left to check.`, settings.Filename)
}

// pillarReport is reportPillar of checkWithPillars up to printResult: pillarReport of source-pillars.ts and what each
// report adds (security's files and taint coverage, the markup scans). It returns the lines the report printed.
func (c *Context) pillarReport(scan *plan.SourceScan, result *jsv.Object, command string, taintCoverage *jsv.Object, securityFiles secfiles.Result) (*jsv.Object, []string, error) {
	pillar := reportNames[command]
	report := result.Clone()
	var taken []any
	for _, item := range finish.Findings(result) {
		if pillarOfFinding(item) == pillar {
			item.Delete("pillar")
			taken = append(taken, item)
		}
	}
	if taken == nil {
		taken = []any{}
	}
	report.Set("findings", taken)
	scanned := func() float64 { value, _ := report.Get("scannedFiles").(float64); return value }
	if coverage, ok := report.Get("standaloneCoverage").(*jsv.Object); ok && pillar != "reliability" {
		checked, _ := coverage.Get("checked").(float64)
		report.Set("scannedFiles", scanned()-checked)
		report.Delete("standaloneCoverage")
	}
	own := scan.AnalyzerSkips[pillar]
	var shared, standalone []model.SkippedFile
	if pillar == "reliability" {
		shared = scan.AnalyzerSkips["performance"]
		standalone = scan.AnalyzerSkips["standaloneReliability"]
	}
	if len(own) > 0 || len(shared) > 0 || len(standalone) > 0 {
		// Both analyzers can fail on the same input. Standalone skips and virtual scripts never entered the common
		// source count, so neither is subtracted.
		failed := map[string]bool{}
		for _, skipped := range slices.Concat(shared, own) {
			if !componentFile(skipped.File) {
				failed[skipped.File] = true
			}
		}
		report.Set("scannedFiles", scanned()-float64(len(failed)))
		appendSkippedFiles(report, skippedFileValues(slices.Concat(shared, own, standalone)))
	}
	var notes []string
	switch command {
	case "sec":
		if taintCoverage != nil {
			report.Set("taintCoverage", taintCoverage)
		}
		// `loadwise sec` on a folder without a config counts the project files, and keeps the source count beside it.
		if sources := scanned(); scan.Source.FilesOnly && securityFiles.ScannedFiles > 0 {
			report.Set("scannedFiles", sources+float64(securityFiles.ScannedFiles))
			report.Set("sourceScannedFiles", sources)
		}
		if err := appendRuleFindings(report, securityFiles.Findings); err != nil {
			return nil, nil, err
		}
		if len(securityFiles.SkippedFiles) > 0 {
			appendSkippedFiles(report, skippedFileValues(securityFiles.SkippedFiles))
		}
	case "perf":
		if scan.PerformanceMarkup != nil {
			if err := c.appendMarkupFindings(report, scan.PerformanceMarkup); err != nil {
				return nil, nil, err
			}
		}
	case "a11y":
		if scan.AccessibilityMarkup == nil {
			return nil, nil, internalFailure("a11y", "its report has no markup scan")
		}
		notes = scan.AccessibilityMarkup.Notes
		if err := c.appendMarkupFindings(report, scan.AccessibilityMarkup); err != nil {
			return nil, nil, err
		}
	}
	return report, notes, nil
}

func componentFile(file string) bool {
	lower := strings.ToLower(file)
	return strings.HasSuffix(lower, ".vue") || strings.HasSuffix(lower, ".svelte")
}

// appendSkippedFiles is `report.skippedFiles = [...(report.skippedFiles ?? []), ...added]`.
func appendSkippedFiles(report *jsv.Object, added []any) {
	existing, _ := report.Get("skippedFiles").([]any)
	report.Set("skippedFiles", slices.Concat(existing, added))
}

// unrecordedSkips are the skipped files that report does not list yet: the source scan and the markup scan each name a
// folder that neither could read.
func unrecordedSkips(report *jsv.Object, skipped []any) []any {
	recorded := map[string]bool{}
	existing, _ := report.Get("skippedFiles").([]any)
	for _, entry := range existing {
		recorded[jsv.MustStringify(entry, 0)] = true
	}
	return slices.DeleteFunc(slices.Clone(skipped), func(entry any) bool { return recorded[jsv.MustStringify(entry, 0)] })
}

// appendMarkupFindings is appendMarkupFindings of cli-markup.ts over the result scanMarkupInGo of engine-markup.ts
// returns: undefined keys restored and related paths in the platform's spelling.
func (c *Context) appendMarkupFindings(report *jsv.Object, markup *plan.MarkupResult) error {
	parsed, err := jsv.Parse(string(markup.Result))
	if err != nil {
		return fmt.Errorf("The markup scan result does not parse: %w", err)
	}
	result, ok := parsed.(*jsv.Object)
	if !ok {
		return errors.New("The markup scan result is not an object.")
	}
	markupScanned, _ := result.Get("scannedFiles").(float64)
	scanned, _ := report.Get("scannedFiles").(float64)
	report.Set("scannedFiles", scanned+markupScanned)
	items, _ := report.Get("findings").([]any)
	for _, finding := range finish.Findings(result) {
		for _, key := range finding.Keys() {
			if marker, ok := finding.Get(key).(*jsv.Object); ok && marker.Len() == 1 && marker.Get("$undefined") == true {
				finding.Set(key, jsv.Undefined)
			}
		}
		c.normalizeRelatedPaths(finding)
		items = append(items, finding)
	}
	report.Set("findings", items)
	if skipped, ok := result.Get("skippedFiles").([]any); ok {
		appendSkippedFiles(report, unrecordedSkips(report, skipped))
	}
	return nil
}

func (c *Context) normalizeRelatedPaths(finding *jsv.Object) {
	related, _ := finding.Get("related").([]any)
	for _, location := range related {
		object, ok := location.(*jsv.Object)
		if !ok {
			continue
		}
		if file, ok := object.Get("file").(string); ok {
			object.Set("file", c.Env.Path.Normalize(file))
		}
	}
}

// pillarReport is one checker's report of a source scan, before its findings are finished.
type pillarReport struct {
	command string
	report  *jsv.Object
	project string
	scan    *plan.SourceScan
	// fixCommand is empty when the report names no command that applies its fixes.
	fixCommand string
}

// finishPillar is printResult of cli-output.ts (or of source-report.ts for security) for one report, with the values
// reportPillar gives it.
func (c *Context) finishPillar(found pillarReport, values sourceValues) finish.Outcome {
	command, report, project, scan := found.command, found.report, found.project, found.scan
	directory := scan.Source.Directory
	pillar := reportNames[command]
	settings := finish.NewSettings(c.Env, c.settingsInput(scan.Settings, nil))
	skipHidden := values.skipHidden && !values.includeContext
	registry := source.BuildersWith(c.Env.SourceBuilderOptions())
	loader := c.Env.Loader()
	format := "text"
	if values.json {
		format = "json"
	}
	includeContextual := values.includeContext
	run := finish.SourceRun{
		Pillar:            pillar,
		Result:            report,
		Project:           project,
		HasProject:        true,
		Settings:          settings,
		Skipped:           finish.SelectSkippedRules(skipHidden, settings.MayShowHiddenRule),
		Ignore:            values.ignore,
		IncludeContextual: &includeContextual,
		MinImpact:         values.minImpact,
		FailOn:            values.failOn,
		AttachFixes: func(findings []*jsv.Object) string {
			return sitefix.AttachSource(findings, loader, registry, sitefix.Options{})
		},
		NeedsJavaScriptFix: finish.PortedExcept(source.AllJavaScriptRules(), func(ruleID string) bool {
			_, ported := registry[ruleID]
			return ported
		}),
		Output: text.SourceOptions{
			Format:              format,
			FixCommand:          found.fixCommand,
			IncludeContextual:   values.includeContext,
			FailOn:              values.failOn,
			Pillar:              pillar,
			Root:                c.Env.Cwd,
			RepositoryDirectory: directory,
		},
	}
	if scope := c.Plan.ChangedLines; scope != nil && scope.Source != nil {
		run.ChangedLines = true
		changed := scope.Source
		if command == "sec" {
			run.FilterFindings = func(findings []*jsv.Object) []*jsv.Object {
				var sourceFindings, deps []*jsv.Object
				for _, f := range findings {
					if f.Get("ruleId") == "dependency-known-vulnerability" {
						deps = append(deps, f)
					} else {
						sourceFindings = append(sourceFindings, f)
					}
				}
				kept := changes.KeepChangedFindings(sourceFindings, changed, c.Env.Cwd, c.Env.Path)
				return append(kept, deps...)
			}
		} else {
			run.Output.CheckChangedLines = c.changedFixLines(command)
			run.FilterFindings = func(findings []*jsv.Object) []*jsv.Object {
				return changes.KeepChangedFindings(findings, changed, c.Env.Cwd, c.Env.Path)
			}
		}
	}
	ignored := values.ignore
	run.Baseline = c.baselineFor(baselineScan{
		checker:        command,
		pillar:         pillar,
		projectRoot:    directory,
		idRoot:         c.Env.FindProjectRoot(c.Env.Resolve(project)),
		absoluteFileOf: func(file string) string { return c.Env.Resolve(file) },
		scannedPaths:   c.standalone.namedPaths(),
		workspaces:     values.workspace,
		ignoredRules:   ignored,
		minImpact:      values.minImpact,
		dependencies:   report.Has("dependencyCoverage"),
		partial: values.staged || values.changedSince != "" || len(values.workspace) > 0 || len(ignored) > 0 ||
			values.minImpact != "" || finish.IncompleteDependencyCoverage(report, true) != "",
	})
	if c.standalone != nil {
		c.standalone.adjustSource(&run)
	} else if (command == relCommand || command == perfCommand) && c.check.FixSelection != nil {
		selection := *c.check.FixSelection
		run.PreserveSelectedIDs = command == perfCommand || (selection != "" && selection != "all")
	}
	if command == "sec" {
		return c.finishSecurity(run)
	}
	return c.Env.FinishSourcePillar(run)
}

// fixAllCommand is the fix command suggested for a report of the source child: no named files. A changed-line scope is
// repeated by the unified `fix` command, whose project is the folder the child was given.
func (c *Context) fixAllCommand(command string, project string, values sourceValues) string {
	if values.staged || values.changedSince != "" {
		return c.changedFixCommand(command, project, values)
	}
	inputs := sourceFixInputs(project, values.workspace)
	if values.loadwiseConfig != "" {
		inputs = append(inputs, text.OptionArguments("--loadwise-config", values.loadwiseConfig)...)
	}
	parts := []string{"npx loadwise " + command}
	for _, input := range inputs {
		parts = append(parts, text.QuoteArgument(input, c.Env.Path.IsWindows()))
	}
	return strings.Join(parts, " ")
}

func sourceFixInputs(project string, workspaces []string) []string {
	var inputs []string
	if project != "" {
		if strings.HasPrefix(project, "-") {
			project = "./" + project
		}
		inputs = append(inputs, "-p", project)
	}
	for _, workspace := range workspaces {
		inputs = append(inputs, text.OptionArguments("--workspace", workspace)...)
	}
	return inputs
}

// Source ranges use absolute keys, while maint uses project-relative names.
// A missing path may simply be outside the checker's Git pathspec.
func (c *Context) changedFixLines(command string) text.ChangedLineCheck {
	scope := c.Plan.ChangedLines
	return func(file string, first, last int) (inside, known bool) {
		var ranges []changes.LineRange
		if command == maintCommand {
			ranges, known = scope.Maint.Ranges[file]
		} else {
			ranges, known = scope.Source[system.FileKey(c.Env.Resolve(file))]
		}
		return slices.ContainsFunc(ranges, func(span changes.LineRange) bool {
			return span.Start <= first && last <= span.End
		}), known
	}
}

// changedFixCommand is changedFixCommand of fix-command.ts.
func (c *Context) changedFixCommand(command string, project string, values sourceValues) string {
	parts := []string{"npx", "loadwise", "fix", "--only", command}
	if project != "" && project != "." {
		if filepath.IsAbs(project) {
			parts = append(parts, project)
		} else {
			parts = append(parts, "./"+project)
		}
	}
	if values.loadwiseConfig != "" {
		parts = append(parts, text.OptionArguments("--config", values.loadwiseConfig)...)
	}
	for _, name := range values.workspace {
		parts = append(parts, text.OptionArguments("--workspace", name)...)
	}
	if values.staged {
		parts = append(parts, "--staged")
	} else {
		parts = append(parts, text.OptionArguments("--changed-since", values.changedSince)...)
	}
	for index, part := range parts {
		parts[index] = text.QuoteArgument(part, c.Env.Path.IsWindows())
	}
	return strings.Join(parts, " ")
}
