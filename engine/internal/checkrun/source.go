package checkrun

import (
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
		return c.failedChild(scan.Source.Commands, child.Notes, childFailure{message: failure.Message, internal: failure.Internal},
			c.check.Baseline.WriteBaseline != nil)
	}
	commands := scan.Source.Commands
	shared := len(commands) > 1
	securityAlone := !shared && commands[0] == "sec"
	values, err := parseSourceArgv(child.Argv)
	if err != nil {
		return nil, err
	}
	check := c.Plan.Check
	if !samePath(c.Env.Resolve(scan.Source.Directory), c.Env.Resolve(check.Directory)) && values.loadwiseConfig == "" {
		return nil, unsupported("a source checker whose settings folder differs from the check's")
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
	if !securityAlone && !namesFiles &&
		slices.ContainsFunc(commands, func(command string) bool { return command != "a11y" }) {
		projects := []string{project}
		if workspace != nil {
			projects = workspace.Configs
		}
		schemaScan := scan.SchemaFindings
		if schemaScan == nil {
			schemaScan = func() ([]*rule.Finding, error) { return c.prismaSchemaFindings(projects) }
		}
		schemaFindings, err := schemaScan()
		if err != nil {
			return nil, err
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
	// Node runs security as a process of its own when it is the only source checker or writes a baseline.
	ownProcess := securityAlone || check.Baseline.WriteBaseline != nil
	if withSecurity {
		found, err := scan.SecurityFiles()
		if err != nil {
			return nil, unsupported("a security file scan that fails (%v)", err)
		}
		securityFiles = found
		if dependencies, stderr, err = c.addSecurityNotes(stderr, found.Stderr, scan.Source.Directory, values.online, ownProcess); err != nil {
			return nil, err
		}
	}

	reports := make([]*jsv.Object, len(commands))
	reportNotes := make([][]string, len(commands))
	for index, command := range commands {
		report, notes, err := c.pillarReport(scan, result, command, taintCoverage, securityFiles)
		if err != nil {
			return nil, err
		}
		if command == "sec" {
			notes = append(notes, dependencies.addTo(report, ownProcess)...)
		}
		reports[index], reportNotes[index] = report, notes
	}
	if !shared && !withSecurity {
		if note := c.emptyIgnoredNote(reports[0]); note != "" {
			stderr = append(stderr, note)
		}
	}
	readOnly := workspace != nil && workspace.ReadOnly
	outcomes := make([]finish.Outcome, len(commands))
	var group sync.WaitGroup
	for index, command := range commands {
		if command == "sec" && dependencies.failed() {
			outcomes[index] = finish.Outcome{Code: invalidInputExitCode}
			continue
		}
		group.Go(func() {
			fixCommand := ""
			switch {
			case readOnly:
			case c.standalone != nil:
				fixCommand = c.standalone.fixCommand(command, project)
			default:
				fixCommand = c.fixAllCommand(command, project, shared, values)
			}
			outcomes[index] = c.finishPillar(command, reports[index], project, scan.Source.Directory, fixCommand, values)
		})
	}
	group.Wait()

	runs := map[string]*text.ChildRun{}
	writingBaseline := check.Baseline.WriteBaseline != nil
	// Node writes a baseline with one child per checker, whose own notes this shared scan cannot tell apart.
	if writingBaseline && shared && len(child.Notes) > 0 {
		return nil, unsupported("--write-baseline with notes of the source scan")
	}
	var childStderr, failures strings.Builder
	for _, line := range stderr {
		childStderr.WriteString(line + "\n")
	}
	hasAutomaticFixes := false
	for index, command := range commands {
		outcome := outcomes[index]
		if len(outcome.Fallback) > 0 {
			return nil, unsupported("%s fixes only JavaScript builds (%s)", reportNames[command], strings.Join(outcome.Fallback, ", "))
		}
		if writingBaseline && shared && command != "sec" && (len(outcome.Stderr) > 0 || command != "a11y" && len(reportNotes[index]) > 0) {
			return nil, unsupported("--write-baseline with notes of the %s report", reportNames[command])
		}
		for _, line := range reportNotes[index] {
			childStderr.WriteString(line + "\n")
		}
		childStderr.WriteString(outcome.Stderr)
		if outcome.Failure != nil {
			message, err := baselineMessage(outcome.Failure)
			if err != nil {
				return nil, err
			}
			if shared {
				message = "The " + reportNames[command] + " checker failed: " + message
			}
			failures.WriteString(text.TerminalSafe(message) + "\n")
		}
		code := outcome.Code
		if skipped, _ := reports[index].Get("skippedFiles").([]any); len(skipped) > 0 {
			code = invalidInputExitCode
		}
		run := &text.ChildRun{Code: code, Stdout: outcome.Stdout}
		if outcome.Signals.Text {
			count := outcome.Signals.FindingCount
			run.FindingCount = &count
			hasAutomaticFixes = hasAutomaticFixes || outcome.Signals.HasAutomaticFixes
		}
		runs[command] = run
	}
	first := runs[commands[0]]
	// The reports fail in a later turn of Node's event loop, after every report has printed its notes.
	childStderr.WriteString(failures.String())
	for _, line := range scan.ExitNotes {
		childStderr.WriteString(line + "\n")
	}
	first.Stderr = childStderr.String()
	if writingBaseline && shared {
		// Each checker's own child would print these: the security scan's notes, and the markup notes.
		first.Stderr = ""
		for index, command := range commands {
			switch command {
			case "sec":
				runs[command].Stderr = childStderr.String()
			case "a11y":
				for _, line := range reportNotes[index] {
					runs[command].Stderr += line + "\n"
				}
			}
		}
	}
	first.HasAutomaticFixes = hasAutomaticFixes
	return runs, nil
}

// contractRun is run of lib/performance/contracts/cli.ts after its comparison: the report `rel contracts` prints
// for the folder, with paths from the folder check runs in.
func (c *Context) contractRun(compared *contracts.Report, ref, directory string, values sourceValues) (*text.ChildRun, error) {
	var converted []*jsv.Object
	root := c.Env.Resolve(directory)
	for _, found := range compared.Findings {
		finding, err := finish.FromRule(found)
		if err != nil {
			return nil, unsupported("a contract finding that does not convert (%v)", err)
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
	merged.Stderr = source.Stderr + compared.Stderr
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
			return nil, unsupported("a reliability report that does not parse")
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

// invalidInputExitCode is invalidInputExitCode of lib/shared/system/exit-codes.ts.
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
// an option this port does not reproduce returns *Unsupported.
func parseSourceArgv(argv []string) (sourceValues, error) {
	values := sourceValues{failOn: "all"}
	if len(argv) == 0 {
		return values, unsupported("a source checker without a command")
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
			return values, unsupported("the source checker option %s", name)
		}
	}
	return values, nil
}

func samePath(left, right string) bool {
	return strings.EqualFold(strings.TrimRight(left, `\/`), strings.TrimRight(right, `\/`))
}

// taintLimitMessage is noteFor of lib/security/taint/limits.ts; "" when no limit was reached.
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
			return unsupported("a finding that does not convert (%v)", err)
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
func (c *Context) emptyIgnoredNote(report *jsv.Object) string {
	settings := c.Plan.Check.Settings
	if !settings.HasIgnore() {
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
			return nil, nil, unsupported("an accessibility report without its markup scan")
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

// appendMarkupFindings is appendMarkupFindings of cli-markup.ts over the result scanMarkupInGo of engine-markup.ts
// returns: undefined keys restored and related paths in the platform's spelling.
func (c *Context) appendMarkupFindings(report *jsv.Object, markup *plan.MarkupResult) error {
	parsed, err := jsv.Parse(string(markup.Result))
	if err != nil {
		return unsupported("a markup result that does not parse (%v)", err)
	}
	result, ok := parsed.(*jsv.Object)
	if !ok {
		return unsupported("a markup result that is not an object")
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
		if related, ok := finding.Get("related").([]any); ok {
			for _, location := range related {
				if object, ok := location.(*jsv.Object); ok {
					if file, ok := object.Get("file").(string); ok {
						object.Set("file", c.Env.Path.Normalize(file))
					}
				}
			}
		}
		items = append(items, finding)
	}
	report.Set("findings", items)
	if skipped, ok := result.Get("skippedFiles").([]any); ok {
		appendSkippedFiles(report, skipped)
	}
	return nil
}

// finishPillar is printResult of cli-output.ts (or of source-report.ts for security) for one report, with the values
// reportPillar gives it.
func (c *Context) finishPillar(command string, report *jsv.Object, project, directory, fixCommand string, values sourceValues) finish.Outcome {
	check := c.Plan.Check
	pillar := reportNames[command]
	settings := finish.NewSettings(c.Env, c.settingsInput(check.Settings, nil))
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
			FixCommand:          fixCommand,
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
		partial: values.staged || values.changedSince != "" || len(values.workspace) > 0 || len(ignored) > 0 ||
			values.minImpact != "" || finish.IncompleteDependencyCoverage(report, true) != "",
	})
	if c.standalone != nil {
		c.standalone.adjustSource(&run)
	}
	if command == "sec" {
		return c.finishSecurity(run)
	}
	return c.Env.FinishSourcePillar(run)
}

// fixAllCommand is fixAllCommand of lib/shared/fix/fix-command.ts for a report of the source child: no named files,
// and the child names no engine, so perf and rel add `--engine js` only beside --with. A changed-line scope is repeated by
// the unified `fix` command, whose project is the folder the child was given.
func (c *Context) fixAllCommand(command string, project string, shared bool, values sourceValues) string {
	if values.staged || values.changedSince != "" {
		return c.changedFixCommand(command, project, values)
	}
	inputs := []string{"-p", project}
	for _, name := range values.workspace {
		inputs = append(inputs, "--workspace", name)
	}
	if values.loadwiseConfig != "" {
		inputs = append(inputs, "--loadwise-config", values.loadwiseConfig)
	}
	if shared && (command == "perf" || command == "rel") {
		inputs = append(inputs, "--engine", "js")
	}
	parts := []string{"npx loadwise " + command}
	for _, input := range inputs {
		parts = append(parts, text.QuoteArgument(input, c.Env.Path.IsWindows()))
	}
	return strings.Join(parts, " ")
}

// changedFixCommand is changedFixCommand of fix-command.ts.
func (c *Context) changedFixCommand(command string, project string, values sourceValues) string {
	option := func(parts []string, flag, value string) []string {
		if strings.HasPrefix(value, "-") {
			return append(parts, flag+"="+value)
		}
		return append(parts, flag, value)
	}
	parts := []string{"npx", "loadwise", "fix", "--only", command}
	if project != "" && project != "." {
		if filepath.IsAbs(project) {
			parts = append(parts, project)
		} else {
			parts = append(parts, "./"+project)
		}
	}
	if values.loadwiseConfig != "" {
		parts = option(parts, "--config", values.loadwiseConfig)
	}
	for _, name := range values.workspace {
		parts = option(parts, "--workspace", name)
	}
	if values.staged {
		parts = append(parts, "--staged")
	} else {
		parts = option(parts, "--changed-since", values.changedSince)
	}
	for index, part := range parts {
		parts[index] = text.QuoteArgument(part, c.Env.Path.IsWindows())
	}
	return strings.Join(parts, " ")
}
