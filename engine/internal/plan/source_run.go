package plan

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes/flowskips"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/orm"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// execute runs the source child's scan to its end with Options.Engine: the perf markup scan and analyzeCliSources of
// checkWithPillars (cli-scan.ts), and the a11y markup scan its report reads.
func (run *sourceRun) execute() (scan *SourceScan) {
	source := run.source
	scan = &SourceScan{Source: source, Pillars: run.pillars, AnalyzerSkips: map[string][]model.SkippedFile{}}
	run.result = scan
	run.noteKeys = map[string]bool{}
	scan.NoteKeys = run.noteKeys
	defer func() {
		switch recovered := recover().(type) {
		case nil:
		case notReproduced:
			scan.Unsupported = recovered.reason
		case *Error:
			scan.Failure = recovered
			scan.Unsupported = "a source checker that fails (" + recovered.Message + ")"
		default:
			panic(recovered)
		}
	}()
	// The project listings of the sweeps run git, as the Node child does.
	defer scanservice.EnableGit()()
	if source.MarkupIncomplete {
		stopUnsupported("a markup listing that skipped files")
	}
	// Both markup scans' Astro checks run first, so a check the Node CLI must run stops before the programs.
	if slices.Contains(source.Commands, "a11y") {
		run.checkAstro(source.AccessibilityMarkup)
	}
	if markup := source.Markup; markup != nil && len(markup.Files) > 0 {
		run.checkAstro(markup)
	}
	scan.SecurityFiles = run.startSecurityFiles()
	// `loadwise sec` reads no schema files.
	if start := run.options.StartSchemaScan; start != nil && !run.securityAlone() {
		scan.SchemaFindings = start(run.argv, source)
	}
	if markup := source.Markup; markup != nil && len(markup.Files) > 0 {
		scan.PerformanceMarkup = run.runMarkup(markup)
		for _, line := range scan.PerformanceMarkup.Notes {
			run.note(line)
		}
		run.allowNoSources = hasMarkupCoverage(scan.PerformanceMarkup)
	}
	if source.SkipProgram {
		scan.Skipped = true
	} else {
		run.merged = &mergedScan{
			findings:          []*rule.Finding{},
			referenceFindings: jskit.NewMap[string, *rule.Finding](),
			scanned:           jskit.NewSet[string](),
			unresolved:        jskit.NewSet[string](),
			analyzerSkips:     scan.AnalyzerSkips,
			emails:            perfanalysis.EmailPrograms(),
		}
		run.printedWorkerLines = map[string]bool{}
		run.prepare()
		run.carrier = run.newCarrier()
		run.scanSources()
	}
	if slices.Contains(source.Commands, "a11y") {
		scan.AccessibilityMarkup = run.accessibilityMarkup()
	}
	return scan
}

// hasMarkupCoverage is hasMarkupCoverage of cli-markup.ts.
func hasMarkupCoverage(markup *MarkupResult) bool {
	var result struct {
		ScannedFiles int               `json:"scannedFiles"`
		SkippedFiles []json.RawMessage `json:"skippedFiles"`
	}
	_ = json.Unmarshal(markup.Result, &result)
	return result.ScannedFiles > 0 || len(result.SkippedFiles) > 0
}

// accessibilityMarkup is markupScan(markupInput, 'a11y') of reportPillar: its notes print when that report is made.
func (run *sourceRun) accessibilityMarkup() *MarkupResult {
	markup := run.source.AccessibilityMarkup
	if markup == nil {
		return &MarkupResult{Result: json.RawMessage(`{"scannedFiles":0,"findings":[]}`)}
	}
	return run.runMarkup(markup)
}

// checkAstro stops a scan whose markup payload has Astro components this run cannot reproduce.
func (run *sourceRun) checkAstro(markup *workspace.MarkupPayload) {
	if markup == nil {
		return
	}
	if len(markup.AstroErrors) > 0 {
		stopUnsupported("an Astro component that cannot be read")
	}
	if len(markup.AstroSources) > 0 && run.options.AstroDocument == nil {
		stopUnsupported("Astro components without their parsed documents")
	}
}

// runMarkup is scanMarkupInGo of engine-markup.ts for a payload discovery planned.
func (run *sourceRun) runMarkup(markup *workspace.MarkupPayload) *MarkupResult {
	run.checkAstro(markup)
	request, err := run.markupRequest(markup)
	if err != nil {
		stopUnsupported("an Astro component the compiler fails on (%v)", err)
	}
	replies, err := run.options.Engine([]byte(request))
	if err != nil {
		stopUnsupported("a markup scan the engine failed (%v)", err)
	}
	for _, reply := range replies {
		if reply.Scan != "markup" {
			continue
		}
		if reply.Kind != "scan" || len(reply.Result) == 0 || string(reply.Result) == "null" {
			stopUnsupported("a markup scan the engine failed (%s)", reply.Message)
		}
		return &MarkupResult{Result: reply.Result, Notes: run.noteLines(reply.Notes, nil)}
	}
	stopUnsupported("a markup scan the engine returned no result for")
	return nil
}

// finishScan is the end of scanSources (projects.ts) once every program ran: the package notes, the merged and
// standalone findings, the coverage counts and the ScanResult.
func (run *sourceRun) finishScan() {
	merged := run.merged
	entries := make([]model.ScanEntry, len(run.source.Entries))
	for index, entry := range run.source.Entries {
		entries[index] = model.ScanEntry{Config: entry.Config, Scope: entry.Scope, Companion: entry.Companion, Explicit: entry.Explicit}
	}
	workspaceFor := func(directory string) map[string]string {
		packages := map[string]string{}
		for _, pair := range run.workspaceFor(resolveNative(directory)) {
			if _, known := packages[pair[0]]; !known {
				packages[pair[0]] = system.NormalizeSlashes(pair[1])
			}
		}
		return packages
	}
	for _, note := range perfanalysis.MissingPackageNotes(run.carrier, entries, workspaceFor, merged.unresolved) {
		run.note(note)
	}
	findings := merged.findings
	findings = append(findings, merged.referenceFindings.Values()...)
	perfanalysis.SchemaToolingTracker(run.tracksSchemaTooling, run.resolvedKey).Clear(findings, nil)
	run.clearEmailContexts(findings)
	coverage := &model.StandaloneCoverage{}
	firstStandaloneSkip := len(run.skipped.Entries)
	if slices.Contains(run.pillars, reliabilityPillar) {
		findings = append(findings, run.standaloneFindings(coverage)...)
	}
	flowskips.NoteFlowSkips(childSink{run}, run.skipped)
	checked := merged.scanned.Len() + run.components.Size() + coverage.Checked
	if checked == 0 && run.onlyFiles == nil && len(run.skipped.Entries) == 0 && !run.allowNoSources {
		throw(NoSourceFiles)
	}
	if len(run.skipped.Entries) > firstStandaloneSkip {
		merged.analyzerSkips["standaloneReliability"] = append(merged.analyzerSkips["standaloneReliability"],
			run.skipped.Entries[firstStandaloneSkip:]...)
		run.skipped.Entries = run.skipped.Entries[:firstStandaloneSkip]
	}
	slices.SortStableFunc(findings, coresyntaxast.CompareFindings)
	scan := run.result
	scan.ScannedFiles, scan.StandaloneCoverage = orm.CountsWithStandalone(merged.scanned.Len(), coverage)
	scan.Findings = findings
	scan.SkippedFiles = run.skipped.Entries
	scan.BatchedConfigs = run.batchedConfigs
	scan.Taint = merged.taint
}

// clearEmailContexts is emails.clear(findings) of scanSources. Its fileKey resolves a finding's relative file against
// the working directory, and the engine's FileKey leaves a relative path relative, so the findings it reads carry the
// resolved file.
func (run *sourceRun) clearEmailContexts(findings []*rule.Finding) {
	var originals, resolved []*rule.Finding
	for _, finding := range findings {
		if finding.String("contextualReason") != collections.StaticEmailContext {
			continue
		}
		probe := &rule.Finding{Object: *finding.Object.Clone()}
		if file := finding.File(); file != "" {
			probe.Set("file", nodePath().Resolve(run.cwd, file))
		}
		originals, resolved = append(originals, finding), append(resolved, probe)
	}
	run.merged.emails.Clear(resolved)
	for index, finding := range originals {
		if _, kept := resolved[index].Get("contextualReason"); !kept {
			finding.Delete("contextualReason")
		}
	}
}

var implementationExtension = regexp.MustCompile(`(?i)\.[cm]?[jt]sx?$`)

// isImplementationFile is implementationFile of standalone-sources.ts, /(?<!\.d)\.[cm]?[jt]sx?$/i.
func isImplementationFile(file string) bool {
	match := implementationExtension.FindStringIndex(file)
	return match != nil && !strings.HasSuffix(strings.ToLower(file[:match[0]]), ".d")
}

// standaloneKey is standaloneKey of standalone-sources.ts; its fileKey resolves a relative file, such as a skipped
// file's, against the working directory.
func (run *sourceRun) standaloneKey(file string) string {
	return canonicalFileName(fileKey(nodePath().Resolve(run.cwd, file)))
}

// standaloneFindings is standaloneReliabilityFindings of projects.ts with standaloneFindings of
// standalone-sources.ts, the files checked in one engine request.
func (run *sourceRun) standaloneFindings(coverage *model.StandaloneCoverage) []*rule.Finding {
	checked := map[string]bool{}
	for _, file := range run.source.StandaloneExcluded {
		checked[run.standaloneKey(file)] = true
	}
	for _, skipped := range run.skipped.Entries {
		checked[run.standaloneKey(skipped.File)] = true
	}
	filesIn := run.sweepFiles
	// A carrier that is its own program's file system, so that every file shares one cache of project roots.
	paths := run.newCarrier()
	paths.program.FS = paths
	var files []string
	for _, root := range run.standaloneRoots.Values() {
		for _, relative := range filesIn(root) {
			if !isImplementationFile(relative) {
				continue
			}
			absolute := nodePath().Resolve(run.cwd, root, relative)
			key := run.standaloneKey(absolute)
			if checked[key] || run.isScanned(absolute) || sharedmisc.IsVendoredMinified(absolute) {
				continue
			}
			checked[key] = true
			if (run.onlyFiles != nil && !run.onlyFiles(absolute)) ||
				sharedmisc.IsGeneratedPath(requestnode.RelativeToProject(paths, absolute, false)) {
				coverage.Excluded++
				continue
			}
			files = append(files, absolute)
		}
	}
	if len(files) == 0 {
		return nil
	}
	results := run.checkStandalone(files)
	findings := []*rule.Finding{}
	for index, absolute := range files {
		previousSkips := len(run.skipped.Entries)
		findings = append(findings, run.engineFindings(absolute, &results[index])...)
		if len(run.skipped.Entries) == previousSkips {
			coverage.Checked++
		} else {
			coverage.Skipped++
		}
	}
	for _, finding := range findings {
		finding.Set("file", run.relativeToWorkingDirectory(finding.File()))
		if len(run.pillars) > 1 {
			finding.Set("pillar", reliabilityPillar)
		}
	}
	return findings
}

// checkStandalone is checkStandaloneInGoEngine of go-engine.ts.
func (run *sourceRun) checkStandalone(files []string) []protocol.StandaloneFile {
	request := map[string]any{
		"version":          engineProtocolVersion,
		"currentDirectory": run.cwd,
		"pillars":          []string{},
		"omitInputs":       true,
		"packageRoot":      run.options.PackageRoot,
		"jobs":             []any{},
		"standalone":       files,
		// The engine reads each file as checkStandaloneFile would, so no file is left to Node.
		"readStandaloneSources": true,
	}
	units, rules := listed(run.getenv(onlyEngineUnitsVariable)), listed(run.getenv(onlyEngineRulesVariable))
	if len(units) > 0 || len(rules) > 0 {
		request["only"] = map[string][]string{"units": units, "rules": rules}
	}
	if skip := run.skipRules(); len(skip) > 0 {
		request["skipRules"] = skip
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		stopUnsupported("a standalone request (%v)", err)
	}
	replies, err := run.options.Engine(encoded)
	if err != nil {
		stopUnsupported("a standalone request the engine failed (%v)", err)
	}
	for _, reply := range replies {
		if reply.Kind == "error" {
			stopUnsupported("a standalone request the engine failed (%s)", reply.Message)
		}
		if reply.Kind != "standalone" {
			continue
		}
		if len(reply.Standalone) != len(files) {
			stopUnsupported("an invalid standalone reply")
		}
		for _, check := range reply.Standalone {
			for _, line := range check.Stderr {
				run.note(line)
			}
			if check.Error != "" {
				stopUnsupported("a standalone file the engine failed on (%s)", check.Error)
			}
			if check.Deferred {
				stopUnsupported("a standalone source the engine leaves to Node (%s)", check.File)
			}
		}
		return reply.Standalone
	}
	stopUnsupported("a standalone request the engine returned no reply for")
	return nil
}

// engineFindings is engineFindings of standalone-sources.ts.
func (run *sourceRun) engineFindings(absolute string, check *protocol.StandaloneFile) []*rule.Finding {
	if reason := check.Skipped; reason != "" {
		file := run.relativeToWorkingDirectory(absolute)
		coveragenotes.RecordSkippedFile(childSink{run}, run.skipped, model.SkippedFile{File: file, Reason: reason},
			file+": "+reason+". Skipped that file.")
		return nil
	}
	if unparsed := check.Unparsed; unparsed != nil {
		file := run.relativeToWorkingDirectory(absolute)
		environment := &flowskips.Environment{FS: run.carrier, CurrentDirectory: run.carrier.scan.CurrentDirectory}
		flowskips.RecordUnparsedFile(environment, childSink{run}, run.skipped, absolute, syntaxFailures(unparsed.Failures),
			func(index int) flowskips.UnparsedNote {
				return flowskips.UnparsedFileNote(file, unparsed.Reasons[index])
			})
		return nil
	}
	for _, finding := range check.Findings {
		finding.Set("file", absolute)
	}
	return check.Findings
}

// skipRules is skipFilter of go-engine.ts.
func (run *sourceRun) skipRules() []string {
	return lwconfig.SkipRules(run.check.Settings, run.check, run.getenv)
}
