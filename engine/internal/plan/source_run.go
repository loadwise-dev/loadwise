package plan

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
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
	scan = &SourceScan{Source: source, Settings: run.check.Settings, Pillars: run.pillars, AnalyzerSkips: map[string][]model.SkippedFile{},
		Listing: run.knownListings}
	run.result = scan
	run.noteKeys = map[string]bool{}
	scan.NoteKeys = run.noteKeys
	// The declaration warnings are written as the child ends, whether or not its scan ran to its end.
	defer func() { scan.ExitNotes = modelWarnings(run.modelUsage) }()
	defer func() {
		switch recovered := recover().(type) {
		case nil:
		case defectPanic:
			DebugDetails(run.getenv)
			scan.Failure = &ChildFailure{Message: recovered.message, Internal: true}
		case *Error:
			scan.Failure = &ChildFailure{Message: recovered.Message}
		default:
			DebugDetails(run.getenv)
			scan.Failure = &ChildFailure{Message: fmt.Sprint(recovered), Internal: true}
		}
	}()
	// The project listings of the sweeps run git, as the Node child does.
	defer scanservice.EnableGit()()
	scan.SecurityFiles = run.startSecurityFiles()
	// `loadwise sec` reads no schema files.
	if start := run.options.StartSchemaScan; start != nil && !run.securityAlone() {
		scan.SchemaFindings = start(run.argv, source)
	}
	shared := run.sharesEditorMarkup()
	// An editor that shares template findings reads performance's in the accessibility report, so performance does not
	// scan markup itself and reports a project without a source file.
	if shared && slices.Equal(source.Commands, []string{"perf"}) {
		source.Markup, run.allowNoSources = nil, true
	}
	if run.securityAlone() && holdsOnlyComponents(source) {
		run.allowNoSources = true
	}
	// A source scan that fails still prints the markup's notes, and leaves no scan running.
	defer run.markupScans.Wait()
	defer run.settleMarkup()
	if markup := source.Markup; markup != nil {
		run.startPerformanceMarkup(markup)
	}
	// `loadwise a11y` reads its markup, and prints its notes, before it scans the programs.
	alone := slices.Equal(source.Commands, []string{"a11y"})
	accessibilityMarkup := func() *MarkupResult { return nil }
	if slices.Contains(source.Commands, "a11y") {
		accessibilityMarkup = run.startAccessibilityMarkup()
	}
	if alone {
		scan.AccessibilityMarkup = accessibilityMarkup()
		for _, line := range scan.AccessibilityMarkup.Notes {
			run.note(line)
		}
		scan.AccessibilityMarkup.Notes = nil
		// A check and an editor report a project's templates even without a source file.
		if (run.check.Standalone == nil || run.getenv("LOADWISE_EDITOR_SCAN") == "1") && hasMarkupCoverage(scan.AccessibilityMarkup) {
			run.allowNoSources = true
		}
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
	run.settleMarkup()
	if !alone {
		scan.AccessibilityMarkup = accessibilityMarkup()
	}
	return scan
}

// holdsOnlyComponents is true for a project without a config whose only sources are Vue and Svelte components. They may
// have no script to scan, and security still checks their templates.
func holdsOnlyComponents(source *workspace.Source) bool {
	return len(source.Entries) == 0 && len(source.StandaloneFiles) > 0 &&
		!slices.ContainsFunc(source.StandaloneFiles, func(file string) bool { return !componentFileName.MatchString(file) })
}

// startPerformanceMarkup starts the markup scan of the performance report beside the source scan. Whatever depends on
// its result settles it first, so that the scan reports what it would with the markup scanned ahead of it.
func (run *sourceRun) startPerformanceMarkup(markup *workspace.MarkupPayload) {
	finish := run.startMarkup(markup)
	position := len(*run.notes)
	run.pendingMarkup = func() {
		result := finish()
		run.result.PerformanceMarkup = result
		*run.notes = slices.Insert(*run.notes, position, result.Notes...)
		run.allowNoSources = hasMarkupCoverage(result)
	}
}

// settleMarkup waits for the performance markup scan and takes its notes and coverage.
func (run *sourceRun) settleMarkup() {
	if finish := run.pendingMarkup; finish != nil {
		run.pendingMarkup = nil
		finish()
	}
}

// sharesEditorMarkup is true for a standalone run of an editor that lists each template once, in the accessibility
// report. An editor that does not say either way is an older one, which relies on it.
func (run *sourceRun) sharesEditorMarkup() bool {
	standalone := run.check.Standalone
	return standalone != nil && !standalone.Fix && run.getenv("LOADWISE_EDITOR_SCAN") == "1" &&
		cmp.Or(run.getenv("LOADWISE_EDITOR_SHARED_MARKUP"), "1") == "1"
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

// startAccessibilityMarkup is markupScan(markupInput, 'a11y') of reportPillar: its notes print when that report is made.
func (run *sourceRun) startAccessibilityMarkup() func() *MarkupResult {
	markup := run.source.AccessibilityMarkup
	if markup == nil {
		return func() *MarkupResult {
			return &MarkupResult{Result: json.RawMessage(`{"scannedFiles":0,"findings":[]}`)}
		}
	}
	if run.sharesEditorMarkup() && slices.Equal(run.source.Commands, []string{"a11y"}) {
		both := *markup
		both.Mode = "editor"
		markup = &both
	}
	return run.startMarkup(markup)
}

// startMarkup is scanMarkupInGo of engine-markup.ts for a payload discovery planned. A scan that fails is repeated file
// by file, so that only the files it fails on are left out. The engine scans on a goroutine of its own; the result is
// made, and its notes claim their keys, in the call of the returned function.
func (run *sourceRun) startMarkup(markup *workspace.MarkupPayload) func() *MarkupResult {
	if len(markup.Files) == 0 {
		return func() *MarkupResult {
			return withInventorySkips(&MarkupResult{Result: json.RawMessage(`{"scannedFiles":0,"findings":[]}`), Notes: markup.Notes}, markup.Skipped)
		}
	}
	scanned := make(chan struct{})
	var reply *protocol.Reply
	request, err := run.markupRequest(markup)
	if err != nil {
		close(scanned)
	} else {
		run.markupScans.Go(func() {
			defer close(scanned)
			defer func() {
				if recovered := recover(); recovered != nil {
					err = fmt.Errorf("the markup scan failed (%v)", recovered)
				}
			}()
			reply, err = run.markupReply(request)
		})
	}
	return func() *MarkupResult {
		<-scanned
		if err != nil {
			return withInventorySkips(run.markupFileByFile(markup), markup.Skipped)
		}
		return withInventorySkips(&MarkupResult{Result: reply.Result, Notes: append(slices.Clone(markup.Notes), run.noteLines(reply.Notes, nil)...)}, markup.Skipped)
	}
}

// markupReply is the engine's answer to a markup request.
func (run *sourceRun) markupReply(request *protocol.Request) (*protocol.Reply, error) {
	replies, err := run.options.Engine(request)
	if err != nil {
		return nil, err
	}
	for _, reply := range replies {
		if reply.Scan != "markup" {
			continue
		}
		if reply.Kind != "scan" || len(reply.Result) == 0 || string(reply.Result) == "null" {
			return nil, errors.New(cmp.Or(reply.Message, "the markup scan failed"))
		}
		return reply, nil
	}
	return nil, errors.New("the engine returned no markup result")
}

// markupScanResult is the result of a markup scan as the engine writes it.
type markupScanResult struct {
	ScannedFiles int               `json:"scannedFiles"`
	Findings     []json.RawMessage `json:"findings"`
	SkippedFiles []json.RawMessage `json:"skippedFiles,omitempty"`
}

// markupFileByFile is the markup scan of each file on its own, joined as one.
func (run *sourceRun) markupFileByFile(markup *workspace.MarkupPayload) *MarkupResult {
	joined := markupScanResult{Findings: []json.RawMessage{}}
	notes := slices.Clone(markup.Notes)
	for _, file := range markup.Files {
		single := *markup
		single.Files = []string{file}
		part := markupScanResult{}
		var reply *protocol.Reply
		request, err := run.markupRequest(&single)
		if err != nil {
			err = fmt.Errorf("a markup request (%w)", err)
		} else {
			reply, err = run.markupReply(request)
		}
		if err == nil {
			err = json.Unmarshal(reply.Result, &part)
		}
		if err != nil {
			DebugDetails(run.getenv, err.Error())
			entry, note := run.defectEntry(run.relativeToWorkingDirectory(file), err.Error())
			encoded, _ := json.Marshal(protocol.SkippedFile{File: entry.File, Reason: entry.Reason})
			joined.SkippedFiles, notes = append(joined.SkippedFiles, encoded), append(notes, note)
			continue
		}
		notes = append(notes, run.noteLines(reply.Notes, nil)...)
		joined.ScannedFiles += part.ScannedFiles
		joined.Findings = append(joined.Findings, part.Findings...)
		joined.SkippedFiles = append(joined.SkippedFiles, part.SkippedFiles...)
	}
	result, err := json.Marshal(joined)
	if err != nil {
		stopDefect("a markup result that does not encode (%v)", err)
	}
	return &MarkupResult{Result: result, Notes: notes}
}

// withInventorySkips is `result.skippedFiles = [...inventorySkips, ...(result.skippedFiles ?? [])]`.
func withInventorySkips(markup *MarkupResult, skipped []workspace.SkippedFile) *MarkupResult {
	if len(skipped) == 0 {
		return markup
	}
	result := map[string]json.RawMessage{}
	entries := []json.RawMessage{}
	for _, entry := range skipped {
		encoded, _ := json.Marshal(protocol.SkippedFile{File: entry.File, Reason: entry.Reason})
		entries = append(entries, encoded)
	}
	var scanned []json.RawMessage
	err := json.Unmarshal(markup.Result, &result)
	if existing, ok := result["skippedFiles"]; err == nil && ok {
		err = json.Unmarshal(existing, &scanned)
	}
	if err != nil {
		stopDefect("a markup result that does not parse (%v)", err)
	}
	result["skippedFiles"], _ = json.Marshal(append(entries, scanned...))
	markup.Result, _ = json.Marshal(result)
	return markup
}

// A source directory omitted by discovery or a listing failure affects all analyzers sharing
// the program. Restrict the note to directories in the requested scan.
func (run *sourceRun) recordDirectorySkips() {
	if len(run.source.NamedFiles) != 0 || run.check.IsChangedFile != nil {
		return
	}
	if target := run.source.Workspace; target != nil {
		// Discovery already printed the omitted projects together on stderr.
		for _, folder := range target.OmittedProjects {
			path := filepath.Join(target.Directory, folder)
			if run.check.Settings.IsIgnored(run.cwd, path, true) {
				continue
			}
			skipped := model.SkippedFile{
				File:   run.relativeToWorkingDirectory(path),
				Reason: "Nested project exceeded the auto-discovery limit. Check it separately with -p <folder>.",
			}
			if !coveragenotes.IsSkippedFileRecorded(run.skipped, skipped) {
				run.skipped.Entries = append(run.skipped.Entries, skipped)
			}
		}
	}
	if reporter, ok := run.host.(interface{ SourceDirectoryFailures() map[string]error }); ok {
		for path, err := range reporter.SourceDirectoryFailures() {
			if slices.ContainsFunc(run.source.Entries, func(entry workspace.ScanEntry) bool {
				return entry.Scope == "" || system.IsPathInsideOrEqual(entry.Scope, path)
			}) {
				run.carrier.RecordDirectoryFailure(path, rule.FailureCode(err))
			}
		}
	}
	failures := run.carrier.directoryFailures
	for _, path := range slices.Sorted(maps.Keys(failures)) {
		if run.check.Settings.IsIgnored(run.cwd, path, true) {
			continue
		}
		file := run.relativeToWorkingDirectory(path)
		reason := "Could not list directory (" + failures[path] + ")"
		skipped := model.SkippedFile{File: file, Reason: reason}
		if coveragenotes.IsSkippedFileRecorded(run.skipped, skipped) {
			continue
		}
		run.skipped.Entries = append(run.skipped.Entries, skipped)
		// The markup inventory may have named the directory already.
		if note := files.SkippedDirectoryNote(file, reason); !slices.Contains(*run.notes, note) {
			run.note(note)
		}
	}
}

// finishScan is the end of scanSources (projects.ts) once every program ran: the package notes, the merged and
// standalone findings, the coverage counts and the ScanResult.
func (run *sourceRun) finishScan() {
	run.settleMarkup()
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
	run.clearSharedSchemaToolingReasons(findings)
	run.clearEmailContexts(findings)
	coverage := &model.StandaloneCoverage{}
	firstStandaloneSkip := len(run.skipped.Entries)
	if slices.Contains(run.pillars, reliabilityPillar) && len(run.source.NamedFiles) == 0 {
		findings = append(findings, run.standaloneFindings(coverage)...)
	}
	flowskips.NoteFlowSkips(childSink{run}, run.skipped)
	checked := merged.scanned.Len() + run.components.Size() + coverage.Checked
	if len(run.skipped.Entries) > firstStandaloneSkip {
		merged.analyzerSkips["standaloneReliability"] = append(merged.analyzerSkips["standaloneReliability"],
			run.skipped.Entries[firstStandaloneSkip:]...)
		run.skipped.Entries = run.skipped.Entries[:firstStandaloneSkip]
	}
	run.recordDirectorySkips()
	// A discovered allowJs config with no inputs gets a chance to find sources
	// in the sweep. An ignore setting alone does not resolve that diagnostic.
	requireSources := run.onlyFiles == nil || (run.emptyJSConfig && run.check.IsChangedFile == nil)
	if checked == 0 && requireSources && len(run.skipped.Entries) == 0 && !run.allowNoSources && len(merged.analyzerSkips["standaloneReliability"]) == 0 {
		throw(NoSourceFiles)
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

func (run *sourceRun) supportedScripts(files []string) []string {
	return sharedmisc.SupportedScripts(files, func(absolute, reason string) {
		file := run.relativeToWorkingDirectory(absolute)
		run.skipped.Entries = append(run.skipped.Entries, model.SkippedFile{File: file, Reason: reason})
		run.note(system.TerminalSafe("Note: " + file + ": " + reason + ". Skipped it."))
	})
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
			if checked[key] || run.isScanned(absolute) || sharedmisc.IsVendoredMinified(relative) {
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
	// A folder the sweep could not list is noted as it is listed.
	run.printCarrierNotes()
	files = run.supportedScripts(files)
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
	request := &protocol.Request{Version: engineProtocolVersion, CurrentDirectory: run.cwd, CheckedDirectory: run.check.Directory,
		Pillars: []string{}, OmitInputs: true, PackageRoot: run.options.PackageRoot,
		Jobs: []protocol.Job{}, Standalone: files, ReadStandaloneSources: true,
		Only: onlyFilter(run.getenv), SkipRules: run.skipRules()}
	if standalone := run.check.Standalone; standalone != nil {
		request.Snapshot = standalone.Snapshot
	}
	replies, err := run.options.Engine(request)
	message := "the engine returned no standalone reply"
	if err != nil {
		message = err.Error()
	}
	for _, reply := range replies {
		switch {
		case reply.Kind == "error":
			message = reply.Message
		case reply.Kind == "standalone" && len(reply.Standalone) == len(files):
			for index := range reply.Standalone {
				run.takeStandaloneFailure(&reply.Standalone[index])
			}
			return reply.Standalone
		}
	}
	// Without a reply every file of the sweep is left out.
	results := make([]protocol.StandaloneFile, len(files))
	for index := range results {
		results[index] = protocol.StandaloneFile{Skipped: internalReason(message)}
	}
	run.defect(message)
	return results
}

// takeStandaloneFailure lists a file the engine failed on as skipped. The stack it sends with a panic is a detail.
func (run *sourceRun) takeStandaloneFailure(check *protocol.StandaloneFile) {
	message := check.Error
	if message == "" && check.Deferred {
		message = "the engine did not read the file"
	}
	if message == "" {
		for _, line := range check.Stderr {
			run.note(line)
		}
		return
	}
	DebugDetails(run.getenv, append([]string{message}, check.Stderr...)...)
	run.defect(message)
	check.Skipped = internalReason(message)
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
		flowskips.RecordUnparsedFile(environment, childSink{run}, run.skipped, flowskips.UnparsedFile{Filename: absolute, Failures: syntaxFailures(unparsed.Failures),
			Describe: func(index int) flowskips.UnparsedNote {
				return flowskips.UnparsedFileNote(file, unparsed.Reasons[index])
			}})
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
