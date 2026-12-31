package plan

import (
	"cmp"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes/flowskips"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// defectPanic ends the scan of a source child on a state only a fault in Loadwise can produce.
type defectPanic struct{ message string }

func stopDefect(format string, arguments ...any) {
	panic(defectPanic{message: fmt.Sprintf(format, arguments...)})
}

// nodePath is node:path on this platform.
func nodePath() nodepath.Flavor {
	if runtime.GOOS == "windows" {
		return nodepath.Win32
	}
	return nodepath.Posix
}

// relativeToWorkingDirectory is relativeToWorkingDirectory of posix-path.ts.
func (run *sourceRun) relativeToWorkingDirectory(file string) string {
	return nodePath().RelativePosix(run.cwd, run.cwd, file)
}

// resolvedKey is canonicalFileName(path.resolve(file)), the key of the scanned set.
func (run *sourceRun) resolvedKey(file string) string {
	return canonicalFileName(nodePath().Resolve(run.cwd, file))
}

// noteOnce is noteOnce of coverage-notes.ts over the child's stderr: each key prints once in the child.
func (run *sourceRun) noteOnce(key, line string) {
	if run.takeNoteKey(key) {
		run.note(line)
	}
}

// takeNoteKey reports whether the key has not printed yet, and marks it. A markup scan still running prints first.
func (run *sourceRun) takeNoteKey(key string) bool {
	run.settleMarkup()
	if run.noteKeys[key] {
		return false
	}
	run.noteKeys[key] = true
	return true
}

// childSink prints through the child's stderr with its noteOnce keys.
type childSink struct{ run *sourceRun }

func (sink childSink) Note(line string)          { sink.run.note(line) }
func (sink childSink) NoteOnce(key, line string) { sink.run.noteOnce(key, line) }

// capturedSink is withCapturedNotes of go-engine.ts: the lines are kept, and a keyed note still consumes its key.
type capturedSink struct {
	run   *sourceRun
	lines []string
}

func (sink *capturedSink) Note(line string) { sink.lines = append(sink.lines, line) }
func (sink *capturedSink) NoteOnce(key, line string) {
	if sink.run.takeNoteKey(key) {
		sink.lines = append(sink.lines, line)
	}
}

// scanCarrier is the scan's own file system as the engine's helpers expect one: it names the scan, for process.cwd(),
// and a program that collects the notes a helper prints.
type scanCarrier struct {
	vfs.FS
	scan              *rule.Scan
	program           *rule.Program
	directoryFailures map[string]string
}

func (carrier *scanCarrier) RecordDirectoryFailure(directory, code string) {
	if code == rule.FailureNoEntry || code == rule.FailureNotDirectory {
		return
	}
	if carrier.directoryFailures == nil {
		carrier.directoryFailures = map[string]string{}
	}
	carrier.directoryFailures[filepath.Clean(directory)] = code
}

func (carrier *scanCarrier) LoadwiseScan() *rule.Scan       { return carrier.scan }
func (carrier *scanCarrier) LoadwiseProgram() *rule.Program { return carrier.program }

// componentFiles is a carrier that reads the bytes of a component as the file system under it does.
type componentFiles struct{ *scanCarrier }

func (files componentFiles) ReadFileBytes(path string) ([]byte, bool) {
	return rule.ReadFileBytes(files.FS, path)
}

func (run *sourceRun) newCarrier() *scanCarrier {
	scan := &rule.Scan{
		CurrentDirectory: strings.ReplaceAll(run.cwd, `\`, "/"),
		CheckedDirectory: strings.ReplaceAll(run.check.Directory, `\`, "/"),
		FS:               run.fileSystem,
	}
	return &scanCarrier{FS: run.fileSystem, scan: scan, program: &rule.Program{Scan: scan}}
}

// printCarrierNotes prints what helpers noted through the carrier, in order.
func (run *sourceRun) printCarrierNotes() {
	for _, note := range run.carrier.program.TakeKeyedNotes() {
		if note.Key == "" {
			run.note(note.Line)
		} else {
			run.noteOnce(note.Key, note.Line)
		}
	}
}

// noteLines is noteLines of go-engine.ts: the lines a list of engine notes prints, with the notes of a position in
// inserted placed before the note at that position.
func (run *sourceRun) noteLines(notes []protocol.Note, inserted map[int][]string) []string {
	lines := []string{}
	for index := 0; index <= len(notes); index++ {
		lines = append(lines, inserted[index]...)
		if index == len(notes) {
			break
		}
		note := notes[index]
		if note.Key == "" || run.takeNoteKey(note.Key) {
			lines = append(lines, note.Line)
		}
	}
	return lines
}

// finishedOutcome is a ProgramOutcome as finishOutcome of go-engine.ts leaves it, with the stderr of its JobResult.
type finishedOutcome struct {
	findings      []*rule.Finding
	scanned       []string
	unresolved    []string
	skippedFiles  []model.SkippedFile
	flowSkips     int
	analyzerSkips map[string][]model.SkippedFile
	emailRoutes   []json.RawMessage
	taintTotals   taintTotals
	stderr        []string
	modelUsage    []json.RawMessage

	schemaUses       []json.RawMessage
	toolingFunctions []json.RawMessage
}

// taintTotals are the taint analysis limits a program reached.
type taintTotals struct {
	CallDepth   int `json:"callDepth"`
	HelperSize  int `json:"helperSize"`
	CallSiteCap int `json:"callSiteCap"`
}

func (totals *taintTotals) add(other taintTotals) {
	totals.CallDepth += other.CallDepth
	totals.HelperSize += other.HelperSize
	totals.CallSiteCap += other.CallSiteCap
}

// sourcePillarOf is sourcePillarOf of rule-registry.ts.
func sourcePillarOf(ruleID, analyzerPillar string) string {
	if lwconfig.PillarOfRule(ruleID) == reliabilityPillar {
		return reliabilityPillar
	}
	return analyzerPillar
}

// finishOutcome is finishOutcome of go-engine.ts.
func (run *sourceRun) finishOutcome(reply *protocol.Reply) *finishedOutcome {
	outcome := reply.Outcome
	finished := &finishedOutcome{
		findings:      []*rule.Finding{},
		unresolved:    outcome.UnresolvedPackages,
		analyzerSkips: map[string][]model.SkippedFile{},
		emailRoutes:   outcome.EmailRoutes,
		modelUsage:    outcome.ModelUsage,

		schemaUses:       outcome.SchemaUses,
		toolingFunctions: outcome.ToolingFunctions,
	}
	for _, group := range outcome.Groups {
		for _, finding := range group.Findings {
			file, ok := finding.Get("file")
			name, isText := file.(string)
			if !ok || !isText {
				name = group.File
			}
			finding.Set("file", run.relativeToWorkingDirectory(name))
			if related, ok := finding.Get("related"); ok {
				finding.Set("related", run.relativeLocations(related))
			}
			if len(run.pillars) > 1 {
				finding.Set("pillar", sourcePillarOf(finding.RuleID(), group.Analyzer))
			}
			finished.findings = append(finished.findings, sharedmisc.ToComponentFinding(finding, group.File))
		}
	}
	for _, plan := range reply.Plans {
		if plan.Finding >= 0 && plan.Finding < len(finished.findings) && plan.Plans != nil {
			finished.findings[plan.Finding].Plans = plan.Plans
		}
	}
	slices.SortStableFunc(finished.findings, coresyntaxast.CompareFindings)
	finished.scanned = make([]string, len(outcome.Scanned))
	for index, file := range outcome.Scanned {
		finished.scanned[index] = run.resolvedKey(file)
	}
	finished.skippedFiles, finished.flowSkips, finished.stderr = run.recordSkippedFiles(outcome.SkippedFiles,
		run.withoutPanicNotes(reply.Notes))
	for pillar, skipped := range outcome.AnalyzerSkips {
		relative := make([]model.SkippedFile, len(skipped))
		for index, entry := range skipped {
			relative[index] = model.SkippedFile{File: run.relativeToWorkingDirectory(entry.File), Reason: entry.Reason}
		}
		finished.analyzerSkips[pillar] = relative
	}
	if len(outcome.TaintTotals) > 0 {
		if err := json.Unmarshal(outcome.TaintTotals, &finished.taintTotals); err != nil {
			stopDefect("an engine outcome's taint totals (%v)", err)
		}
	}
	return finished
}

// analyzerPanicNote starts the note the engine writes, with the stack, when an analyzer panics on a file. The file is
// listed as skipped beside it.
const analyzerPanicNote = "loadwise-engine: panic in "

// withoutPanicNotes keeps the stacks of panicked analyzers for the runs that ask for details.
func (run *sourceRun) withoutPanicNotes(notes []protocol.Note) []protocol.Note {
	return slices.DeleteFunc(slices.Clone(notes), func(note protocol.Note) bool {
		if !strings.HasPrefix(note.Line, analyzerPanicNote) {
			return false
		}
		DebugDetails(run.getenv, note.Line)
		first, _, _ := strings.Cut(note.Line, "\n")
		run.defect(strings.TrimPrefix(first, "loadwise-engine: "))
		return true
	})
}

// relativeLocations is the related-location rewrite of finishOutcome: absolute files become relative.
func (run *sourceRun) relativeLocations(related any) any {
	relative := func(object *rule.Object) *rule.Object {
		if object == nil {
			return object
		}
		value, _ := object.Get("file")
		if file, isText := value.(string); isText && nodePath().IsAbsolute(file) {
			return object.Clone().Set("file", run.relativeToWorkingDirectory(file))
		}
		return object
	}
	switch locations := related.(type) {
	case []*rule.Object:
		rewritten := make([]*rule.Object, len(locations))
		for index, location := range locations {
			rewritten[index] = relative(location)
		}
		return rewritten
	case []any:
		rewritten := make([]any, len(locations))
		for index, location := range locations {
			rewritten[index] = location
			if object, isObject := location.(*rule.Object); isObject {
				rewritten[index] = relative(object)
			}
		}
		return rewritten
	}
	encoded, _ := json.Marshal(related)
	var list []map[string]any
	if json.Unmarshal(encoded, &list) == nil {
		for _, location := range list {
			if file, isText := location["file"].(string); isText && nodePath().IsAbsolute(file) {
				stopDefect("a finding's related location of type %T", related)
			}
		}
	}
	return related
}

// recordSkippedFiles is recordSkippedFiles of go-engine.ts.
func (run *sourceRun) recordSkippedFiles(entries []protocol.SkippedFile, notes []protocol.Note) ([]model.SkippedFile, int, []string) {
	skipped := &coveragenotes.SkippedFiles{Entries: []model.SkippedFile{}}
	notesAt := map[int][]string{}
	environment := &flowskips.Environment{FS: run.carrier, CurrentDirectory: run.carrier.scan.CurrentDirectory}
	for _, entry := range entries {
		file := run.relativeToWorkingDirectory(entry.File)
		if entry.Unparsed == nil {
			skipped.Entries = append(skipped.Entries, model.SkippedFile{File: file, Reason: entry.Reason})
			continue
		}
		unparsed := entry.Unparsed
		sink := &capturedSink{run: run}
		flowskips.RecordUnparsedFile(environment, sink, skipped, flowskips.UnparsedFile{Filename: entry.File, Failures: syntaxFailures(unparsed.Failures),
			Describe: func(index int) flowskips.UnparsedNote {
				return flowskips.UnparsedFileNote(file, unparsed.Reasons[index])
			}})
		notesAt[unparsed.NoteAt] = append(notesAt[unparsed.NoteAt], sink.lines...)
	}
	return skipped.Entries, flowskips.FlowSkipCount(skipped), run.noteLines(notes, notesAt)
}

func syntaxFailures(failures []protocol.SyntaxFailure) []flowskips.SyntaxFailure {
	converted := make([]flowskips.SyntaxFailure, len(failures))
	for index, failure := range failures {
		converted[index] = flowskips.SyntaxFailure{Code: failure.Code, Line: failure.Line}
	}
	return converted
}

// joinParts is joinParts of go-programs.ts: the parts of a program split across engine workers, as one outcome.
func joinParts(parts []*finishedOutcome) *finishedOutcome {
	joined := &finishedOutcome{findings: []*rule.Finding{}, analyzerSkips: map[string][]model.SkippedFile{}}
	unresolved := jskit.NewSet[string]()
	for _, part := range parts {
		joined.stderr = append(joined.stderr, part.stderr...)
		for _, pillar := range []string{performancePillar, reliabilityPillar, accessibilityPillar} {
			if skipped, ok := part.analyzerSkips[pillar]; ok {
				joined.analyzerSkips[pillar] = append(joined.analyzerSkips[pillar], skipped...)
			}
		}
		joined.findings = append(joined.findings, part.findings...)
		joined.scanned = append(joined.scanned, part.scanned...)
		for _, name := range part.unresolved {
			unresolved.Add(name)
		}
		joined.skippedFiles = append(joined.skippedFiles, part.skippedFiles...)
		joined.flowSkips += part.flowSkips
		joined.emailRoutes = append(joined.emailRoutes, part.emailRoutes...)
		joined.modelUsage = append(joined.modelUsage, part.modelUsage...)
		joined.schemaUses = append(joined.schemaUses, part.schemaUses...)
		joined.toolingFunctions = append(joined.toolingFunctions, part.toolingFunctions...)
		joined.taintTotals.add(part.taintTotals)
	}
	slices.SortStableFunc(joined.findings, coresyntaxast.CompareFindings)
	joined.unresolved = unresolved.Values()
	return joined
}

// executePending is runPending of scanSources with the engine in this process: runGoPrograms, then settleProgram
// and mergeOutcome of each job in planned order.
func (run *sourceRun) executePending(jobs []*programJob) {
	request, planned := run.programRequest(jobs)
	replies, err := run.options.Engine(request)
	// A program without an outcome is left out of the report; why says why, by the program's index.
	why := map[int]*protocol.Reply{}
	byIndex := map[int]*protocol.Reply{}
	for _, reply := range replies {
		switch {
		case reply.Kind == "outcome" && reply.Outcome != nil:
			byIndex[reply.Outcome.Index] = reply
		case reply.Kind == "error" && reply.Index != nil:
			why[*reply.Index] = reply
			DebugDetails(run.getenv, append([]string{reply.Message}, reply.Stderr...)...)
		}
	}
	// Go replies in completion order; the notes' keys are consumed in the order the planned jobs are settled.
	finished := map[int]*finishedOutcome{}
	for _, job := range planned {
		reply := byIndex[job.index]
		if reply != nil {
			finished[job.index] = run.finishOutcome(reply)
			continue
		}
		failure := cmp.Or(why[job.index], &protocol.Reply{Message: "the engine returned no result for the program"})
		if err != nil {
			failure = &protocol.Reply{Message: err.Error()}
		}
		finished[job.index] = run.failedProgram(job, failure)
	}
	results := joinPlannedOutcomes(jobs, planned, finished)
	inserted := 0
	for _, job := range jobs {
		outcome := results[job.index]
		for _, line := range outcome.stderr {
			if !run.printedWorkerLines[line] {
				run.printedWorkerLines[line] = true
				run.note(line)
			}
		}
		inserted += run.mergeOutcome(outcome, job, inserted)
	}
}

func joinPlannedOutcomes(jobs, planned []*programJob, finished map[int]*finishedOutcome) map[int]*finishedOutcome {
	if len(jobs) == len(planned) {
		return finished
	}
	results := make(map[int]*finishedOutcome, len(jobs))
	next := 0
	for _, job := range jobs {
		if planned[next] == job {
			results[job.index] = finished[job.index]
			next++
			continue
		}
		// Adjacent jobs can both split. Their parts partition each job's inputs in order.
		var parts []*finishedOutcome
		for remaining := len(job.inputs); remaining > 0; {
			parts = append(parts, finished[planned[next].index])
			remaining -= len(planned[next].inputs)
			next++
		}
		results[job.index] = joinParts(parts)
	}
	return results
}

// failedProgram is the outcome of a program that failed: it is named as skipped, by its config or its first file.
func (run *sourceRun) failedProgram(job *programJob, failure *protocol.Reply) *finishedOutcome {
	// These inputs belong to a failed program. Retrying them with standalone
	// defaults would report them as checked under different compiler options.
	for _, input := range job.inputs {
		run.source.StandaloneExcluded = append(run.source.StandaloneExcluded, filepath.FromSlash(input))
	}
	name := job.config
	for _, files := range [][]string{job.roots, job.inputs} {
		if name == "" && len(files) > 0 {
			name = files[0]
		}
	}
	file := run.relativeToWorkingDirectory(cmp.Or(name, run.cwd))
	var entry model.SkippedFile
	var note string
	if failure.InvalidConfig {
		entry = model.SkippedFile{File: file, Reason: tsconfig.BrokenConfig{File: filepath.FromSlash(name), Message: failure.Message}.Reason()}
		note = system.TerminalSafe("Note: " + entry.Reason)
	} else {
		entry, note = run.defectEntry(file, failure.Message)
	}
	return &finishedOutcome{findings: []*rule.Finding{}, analyzerSkips: map[string][]model.SkippedFile{},
		skippedFiles: []model.SkippedFile{entry}, stderr: []string{note}}
}

// mergeOutcome is mergeOutcome of program-merge.ts.
func (run *sourceRun) mergeOutcome(outcome *finishedOutcome, job *programJob, insertedBefore int) int {
	merged := run.merged
	for _, file := range outcome.scanned {
		merged.scanned.Add(file)
	}
	for _, name := range outcome.unresolved {
		merged.unresolved.Add(name)
	}
	skipped := []model.SkippedFile{}
	for _, entry := range outcome.skippedFiles {
		if !coveragenotes.IsSkippedFileRecorded(run.skipped, entry) {
			skipped = append(skipped, entry)
		}
	}
	at := min(job.skipOffset+insertedBefore, len(run.skipped.Entries))
	run.skipped.Entries = slices.Insert(run.skipped.Entries, at, skipped...)
	flowskips.AddFlowSkips(run.skipped, outcome.flowSkips)
	for _, pillar := range slices.Sorted(mapKeys(outcome.analyzerSkips)) {
		entries := outcome.analyzerSkips[pillar]
		if !analyzerSkipLists[pillar] || entries == nil {
			continue
		}
		list := &coveragenotes.SkippedFiles{Entries: merged.analyzerSkips[pillar]}
		if list.Entries == nil {
			list.Entries = []model.SkippedFile{}
		}
		for _, entry := range entries {
			if !coveragenotes.IsSkippedFileRecorded(list, entry) {
				list.Entries = append(list.Entries, entry)
			}
		}
		merged.analyzerSkips[pillar] = list.Entries
	}
	merged.emails.AddRoutes(emailRouteUses(outcome.emailRoutes))
	run.addSchemaTooling(outcome)
	merged.taint.add(outcome.taintTotals)
	run.modelUsage = append(run.modelUsage, outcome.modelUsage...)
	for _, finding := range outcome.findings {
		run.addFinding(finding, job.merges)
	}
	return len(skipped)
}

var analyzerSkipLists = map[string]bool{
	"performance": true, "reliability": true, "maintainability": true, "security": true, "accessibility": true,
	"standaloneReliability": true,
}

func mapKeys[Value any](values map[string]Value) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		for key := range values {
			if !yield(key) {
				return
			}
		}
	}
}

func emailRouteUses(routes []json.RawMessage) []perfanalysis.EmailRouteUse {
	uses := make([]perfanalysis.EmailRouteUse, 0, len(routes))
	for _, encoded := range routes {
		var pair [2]*string
		if err := json.Unmarshal(encoded, &pair); err != nil || pair[0] == nil {
			stopDefect("an engine outcome's email route %s", encoded)
		}
		uses = append(uses, perfanalysis.EmailRouteUse{File: *pair[0], Route: pair[1]})
	}
	return uses
}

// addFinding is addFinding of scanSources.
func (run *sourceRun) addFinding(finding *rule.Finding, merges bool) {
	if !merges {
		run.merged.findings = append(run.merged.findings, finding)
		return
	}
	key := canonicalFileName(finding.File()) + "\x00" + jsNumber(finding, "line") + "\x00" + jsNumber(finding, "column") +
		"\x00" + finding.RuleID() + "\x00" + finding.String("message")
	coresyntaxast.MergeFinding(run.merged.referenceFindings, key, finding)
}

// jsNumber is a numeric property as a template literal prints it.
func jsNumber(finding *rule.Finding, key string) string {
	value, ok := finding.Get(key)
	if !ok {
		return "undefined"
	}
	switch number := value.(type) {
	case int:
		return fmt.Sprint(number)
	case float64:
		return jskit.NumberToString(number)
	}
	return fmt.Sprint(value)
}
