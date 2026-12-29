package engine

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// A large program's input files are analysed in static shards, each on its own goroutine with a fork of the program:
// the fork shares the parsed and bound files and the module resolution, and has its own checker. Each shard is a
// separate rule.Program, so every program-scoped cache (rule.Key.InProgram and InChecker, and anything keyed by the
// compiler program or the checker) belongs to one shard and one goroutine, exactly as for a program analysed whole.
// A shard sees its files in input order. What a file's analysis produces (findings, notes, skipped files, unresolved
// packages) is kept per file and merged in input order, so the reply does not depend on the number of shards or on
// their timing.

// programCheckersVariable fixes the number of shards (and checkers) of every program: 1 is the serial scan. Without it
// the engine chooses (shardCount).
const programCheckersVariable = "LOADWISE_PROGRAM_CHECKERS"

// minimumShardFiles keeps shards large: each fork's checker resolves the declarations its files reach, so a small
// shard repeats more of that work than it saves.
const minimumShardFiles = 256

// analysisSlots bounds the shards that analyse at once, across every job of the process, to the cores Go runs on.
// A shard holds a slot only while it analyses, never while it waits for anything else. Requests do not overlap within
// a process (Run), so one pool serves all of them.
var analysisSlots = sync.OnceValue(func() chan struct{} {
	return make(chan struct{}, runtime.GOMAXPROCS(0))
})

// programInput is one input file of a job that scanProgram analyses.
type programInput struct {
	file *ast.SourceFile
	// component is the Vue or Svelte component of a script block, which findings and skips are reported against.
	component string
	isScript  bool
	// repeated: an earlier input named the same file. scanProgram skips it unless it is a script block or does not
	// parse, as it skips any file it has scanned.
	repeated bool
}

// A source may disappear between inventory and program creation. Exclude it from
// the shards without losing the results of the program's other inputs.
func programInputs(job *protocol.Job, program *rule.Program, outcome *protocol.Outcome) []programInput {
	var inputs []programInput
	named := map[*ast.SourceFile]bool{}
	for _, input := range job.Inputs {
		if !isSourceInput(input) {
			continue
		}
		file := program.TS.GetSourceFile(input)
		if file == nil {
			reason := "Could not load source"
			if _, code := rule.ReadFileOrFailure(program.FS, input); code != "" {
				reason = "Could not read source (" + code + ")"
			}
			skipped := protocol.SkippedFile{File: input, Reason: reason}
			note := program.Scan.RelativeToWorkingDirectory(input) + ": " + reason + ". Skipped it."
			outcome.SkippedFiles = recordSkippedFile(outcome.SkippedFiles, skipped, program, note)
			continue
		}
		component, isScript := componentOfScript(file.FileName())
		inputs = append(inputs, programInput{file: file, component: component, isScript: isScript, repeated: named[file]})
		named[file] = true
	}
	return inputs
}

// shardBudget is what the shards of one program may use.
type shardBudget struct {
	// cores is the program's share of analysisSlots among the programs its request analyses at once.
	cores int
	// forkBytes is the memory the program's forks may take; negative when unknown, which leaves memory out.
	forkBytes int64
}

// shardCount is the number of shards for a program's inputs. A fixed count applies to every program with as many
// inputs. Otherwise each of the budget's cores may take a shard, but a shard has at least minimumShardFiles files,
// there are no more shards than the largest file divides the program's bytes by (no plan finishes before its largest
// file does), and the forks beyond the loaded program fit the budget's memory (estimatedForkBytes each).
func shardCount(inputs []programInput, budget shardBudget) int {
	if fixed, ok := fixedShardCount(); ok {
		return max(1, min(fixed, len(inputs)))
	}
	count := min(budget.cores, len(inputs)/minimumShardFiles)
	total, largest := 0, 0
	for _, input := range inputs {
		size := len(input.file.Text())
		total += size
		largest = max(largest, size)
	}
	if largest > 0 {
		count = min(count, (total+largest-1)/largest)
	}
	if budget.forkBytes >= 0 {
		count = min(count, 1+int(budget.forkBytes/estimatedForkBytes(total)))
	}
	return max(1, count)
}

func fixedShardCount() (int, bool) {
	value, set := os.LookupEnv(programCheckersVariable)
	if !set {
		return 0, false
	}
	count, err := strconv.Atoi(value)
	return count, err == nil && count > 0
}

// planShards assigns items to count shards, longest processing time first: by size, largest first, ties by name and
// then by position, each to the shard with the fewest bytes so far (the first such shard on a tie). A generated file
// many times the size of the others then fills a shard of its own instead of trailing one. Each shard lists its items
// in their original order.
func planShards(sizes []int, names []string, count int) [][]int {
	order := make([]int, len(sizes))
	for index := range order {
		order[index] = index
	}
	slices.SortStableFunc(order, func(left int, right int) int {
		return cmp.Or(cmp.Compare(sizes[right], sizes[left]), cmp.Compare(names[left], names[right]))
	})
	shards := make([][]int, count)
	loads := make([]int, count)
	for _, index := range order {
		least := 0
		for shard := 1; shard < count; shard++ {
			if loads[shard] < loads[least] {
				least = shard
			}
		}
		shards[least] = append(shards[least], index)
		loads[least] += sizes[index]
	}
	for _, shard := range shards {
		slices.Sort(shard)
	}
	return shards
}

// fileStep is what a file's analysis printed, then optionally a skipped file it recorded with recordSkippedFile.
type fileStep struct {
	notes   []rule.Note
	skipped *protocol.SkippedFile
	// pillar names the analyzer skip list skipped goes to; empty for the outcome's skipped files.
	pillar string
	note   string
}

// fileResult is everything scanProgram takes from one input, in the order it took it.
type fileResult struct {
	steps []fileStep
	// unparsed is a file that does not parse, listed after the steps for Node to classify.
	unparsed   *protocol.SkippedFile
	unresolved []string
	groups     []protocol.FindingGroup
	// claims are the keys the file's analysis claimed (rule.Program.Claim).
	claims []any
	// scanned is the file's name when it counts as scanned.
	scanned string
	// tooling holds schema functions first proven by this file in its shard.
	tooling []toolingFunction
}

// shardFS is a job's file system as one shard reads it: reads are recorded in uncontended local maps and merged into
// the job's sets after the shards finish, and rule.ProgramOfFS finds the shard's program.
type shardFS struct {
	*jobFS
	program *rule.Program
	read    map[string]struct{}
	probed  map[string]struct{}
	listed  map[string]struct{}
	linked  map[string]string
}

func newShardFS(parent *jobFS) *shardFS {
	view := &shardFS{jobFS: parent}
	if !parent.omitInputs {
		view.read = map[string]struct{}{}
		view.probed = map[string]struct{}{}
		view.listed = map[string]struct{}{}
		view.linked = map[string]string{}
	}
	return view
}

func (fileSystem *shardFS) record(set map[string]struct{}, path string) {
	if fileSystem.omitInputs || bundled.IsBundled(path) {
		return
	}
	set[path] = struct{}{}
}

func (fileSystem *shardFS) merge() {
	fileSystem.jobFS.mergeRecorded(fileSystem.read, fileSystem.probed, fileSystem.listed, fileSystem.linked)
}

func (fileSystem *shardFS) ReadFile(path string) (string, bool) {
	if text, ok := fileSystem.virtualScript(path); ok {
		return text, true
	}
	fileSystem.record(fileSystem.read, path)
	return fileSystem.scanFS.ReadFile(path)
}

func (fileSystem *shardFS) ReadFileOrFailure(path string) (string, string) {
	if text, ok := fileSystem.virtualScript(path); ok {
		return text, ""
	}
	fileSystem.record(fileSystem.read, path)
	return fileSystem.scanFS.ReadFileOrFailure(path)
}

func (fileSystem *shardFS) ReadFileBytes(path string) ([]byte, bool) {
	if text, ok := fileSystem.virtualScript(path); ok {
		return []byte(text), true
	}
	fileSystem.record(fileSystem.read, path)
	return fileSystem.scanFS.ReadFileBytes(path)
}

func (fileSystem *shardFS) FileExists(path string) bool {
	if _, ok := fileSystem.virtualScript(path); ok {
		return true
	}
	fileSystem.record(fileSystem.probed, path)
	return fileSystem.scanFS.FileExists(path)
}

func (fileSystem *shardFS) DirectoryExists(path string) bool {
	fileSystem.record(fileSystem.probed, path)
	if fileSystem.skipVirtualWatch(path) {
		return fileSystem.FS.DirectoryExists(path)
	}
	return fileSystem.scanFS.DirectoryExists(path)
}

func (fileSystem *shardFS) GetAccessibleEntries(path string) vfs.Entries {
	fileSystem.record(fileSystem.listed, tspath.RemoveTrailingDirectorySeparator(path))
	return fileSystem.scanFS.GetAccessibleEntries(path)
}

func (fileSystem *shardFS) Stat(path string) vfs.FileInfo {
	fileSystem.record(fileSystem.probed, path)
	if fileSystem.skipVirtualWatch(path) {
		return fileSystem.FS.Stat(path)
	}
	return fileSystem.scanFS.Stat(path)
}

func (fileSystem *shardFS) WalkDir(root string, walk vfs.WalkDirFunc) error {
	if fileSystem.omitInputs {
		return fileSystem.scanFS.WalkDir(root, walk)
	}
	return fileSystem.scanFS.WalkDir(root, func(path string, entry vfs.DirEntry, err error) error {
		if entry != nil && entry.IsDir() {
			fileSystem.record(fileSystem.listed, path)
		}
		return walk(path, entry, err)
	})
}

func (fileSystem *shardFS) Realpath(path string) string {
	var resolved string
	if fileSystem.skipVirtualWatch(path) {
		resolved = fileSystem.FS.Realpath(path)
	} else {
		resolved = fileSystem.scanFS.Realpath(path)
	}
	if !fileSystem.omitInputs && !bundled.IsBundled(path) {
		fileSystem.linked[path] = resolved
	}
	return resolved
}

func (fileSystem *shardFS) LoadwiseProgram() *rule.Program {
	return fileSystem.program
}

// shardHost is the job's compiler host over a shard's file system.
type shardHost struct {
	*programHost
	fs vfs.FS
}

func (host shardHost) FS() vfs.FS { return host.fs }

// forkProgram is a shard's program: a fork of the loaded program with its own checker, caches and notes.
func forkProgram(loaded *loadedProgram) (*rule.Program, *shardFS, func()) {
	view := newShardFS(loaded.fs)
	fork := loaded.program.TS.LoadwiseFork(shardHost{programHost: loaded.host, fs: view})
	typeChecker, release := fork.GetTypeChecker(context.Background())
	program := &rule.Program{
		Scan:    loaded.program.Scan,
		TS:      fork,
		Checker: typeChecker,
		Options: fork.Options(),
		FS:      view,
		Index:   loaded.program.Index,
	}
	view.program = program
	untrack := program.Track()
	if loaded.job.EnablesSchemaTooling {
		perfanalysis.EnableSchemaTooling(program)
	}
	return program, view, func() {
		untrack()
		release()
	}
}

// inShards calls analyze for every input: the inputs of each shard in input order, on one goroutine, with the shard's
// program. The loaded program analyses the first shard; the others run on forks, released when their shard is done.
// When the shards decided a program-wide cache differently (rule.Program.Decide), analyze is called again for every
// input in order on one fresh fork, whose calls replace the shards'. It returns the taint limits each shard reached.
// The budget is every slot and the memory left to the process.
func inShards(loaded *loadedProgram, inputs []programInput, analyze func(program *rule.Program, index int)) []taintpath.TaintLimitHits {
	return inShardsWithin(loaded, inputs, programShardBudget(1), analyze)
}

// inShardsWithin is inShards within a budget.
func inShardsWithin(loaded *loadedProgram, inputs []programInput, budget shardBudget, analyze func(program *rule.Program, index int)) []taintpath.TaintLimitHits {
	hits, decisions := inParallelShards(loaded, inputs, budget, analyze)
	if agree(decisions) {
		return hits
	}
	slots := analysisSlots()
	slots <- struct{}{}
	defer func() { <-slots }()
	program, view, release := forkProgram(loaded)
	defer release()
	defer view.merge()
	for index := range inputs {
		analyze(program, index)
	}
	return []taintpath.TaintLimitHits{taintpath.ProgramTaintHits(program)}
}

// agree reports whether every shard that decided a key decided it alike.
func agree(decisions []map[string]string) bool {
	decided := map[string]string{}
	for _, shard := range decisions {
		for key, value := range shard {
			if earlier, known := decided[key]; known && earlier != value {
				return false
			}
			decided[key] = value
		}
	}
	return true
}

// inParallelShards is inShards without the check of the shards' decisions, which it returns by shard.
func inParallelShards(loaded *loadedProgram, inputs []programInput, budget shardBudget, analyze func(program *rule.Program, index int)) ([]taintpath.TaintLimitHits, []map[string]string) {
	count := shardCount(inputs, budget)
	if count == 1 {
		for index := range inputs {
			analyze(loaded.program, index)
		}
		return []taintpath.TaintLimitHits{taintpath.ProgramTaintHits(loaded.program)}, nil
	}
	sizes := make([]int, len(inputs))
	names := make([]string, len(inputs))
	for index, input := range inputs {
		sizes[index] = len(input.file.Text())
		names[index] = input.file.FileName()
	}
	hits := make([]taintpath.TaintLimitHits, count)
	decisions := make([]map[string]string, count)
	views := make([]*shardFS, count)
	failures := make([]any, count)
	var wait sync.WaitGroup
	for shard, members := range planShards(sizes, names, count) {
		wait.Go(func() {
			slots := analysisSlots()
			slots <- struct{}{}
			defer func() { <-slots }()
			defer func() {
				// A panic outside the analyzers fails the job, as it does in the serial scan (runJob).
				if failure := recover(); failure != nil {
					failures[shard] = failure
				}
			}()
			program := loaded.program
			if shard > 0 {
				fork, view, release := forkProgram(loaded)
				defer release()
				program = fork
				views[shard] = view
			}
			for _, index := range members {
				analyze(program, index)
			}
			hits[shard] = taintpath.ProgramTaintHits(program)
			decisions[shard] = program.Decisions()
		})
	}
	wait.Wait()
	for _, view := range views {
		if view != nil {
			view.merge()
		}
	}
	for _, failure := range failures {
		if failure != nil {
			panic(failure)
		}
	}
	return hits, decisions
}

// analyzeInputs analyses every input in shards and returns the result of each input with the taint limits each shard
// reached.
func (r *scanRun) analyzeInputs(loaded *loadedProgram, inputs []programInput) ([]fileResult, []taintpath.TaintLimitHits) {
	results := make([]fileResult, len(inputs))
	hits := inShardsWithin(loaded, inputs, programShardBudget(r.programsAtOnce()), func(program *rule.Program, index int) {
		results[index] = r.analyzeInput(program, inputs[index])
		if loaded.job.EnablesSchemaTooling {
			results[index].tooling = takeToolingFunctions(program)
		}
	})
	return results, hits
}

// analyzeInput is scanProgram's loop body for one input: what it records goes to the result instead of the outcome.
func (r *scanRun) analyzeInput(program *rule.Program, input programInput) (result fileResult) {
	mark := program.NoteCount()
	step := func(next fileStep) {
		next.notes = program.TakeNotesSince(mark)
		if len(next.notes) > 0 || next.skipped != nil {
			result.steps = append(result.steps, next)
		}
	}
	defer step(fileStep{})
	defer func() { result.claims = program.TakeClaims() }()
	file := input.file
	if input.isScript {
		// addComponentScriptFindings: the markup pass counts the component, so its script is not a scanned file.
		if skipped, note, failed := componentScriptSkip(program, file, input.component); failed {
			step(fileStep{skipped: &skipped, note: note})
			return result
		}
		result.unresolved = unresolvedPackagesOf(program, file)
		r.runAnalyzers(program, file, input.component, &result, step)
		return result
	}
	unparsed := unparsedFile(program, file)
	if input.repeated && unparsed == nil {
		// The earlier input was scanned. This one would have been skipped before anything ran on it.
		program.TakeNotesSince(mark)
		return result
	}
	if unparsed != nil {
		// Node classifies a file that does not parse and prints its note where the reply's notes stood when the file
		// was reached. A CLI of protocol 1 has no such step, so for it the file is listed and noted as one that is
		// neither Flow-typed nor a test file.
		skipped := protocol.SkippedFile{File: file.FileName(), Reason: unparsed.Reasons[0]}
		if r.request.Version < unparsedFilesVersion {
			step(fileStep{skipped: &skipped, note: skipped.Reason + " Skipped that file, which does not parse."})
			return result
		}
		skipped.Unparsed = unparsed
		step(fileStep{})
		result.unparsed = &skipped
		return result
	}
	if scannedAsTSX(file) {
		note := tsxNote(program.Scan.RelativeToWorkingDirectory(file.FileName()))
		program.NoteOnce(note, note)
	}
	result.unresolved = unresolvedPackagesOf(program, file)
	r.runAnalyzers(program, file, file.FileName(), &result, step)
	result.scanned = file.FileName()
	return result
}

// runAnalyzers is runAnalyzers: every analyzer of the request on the file. A failure is recorded against reportedFile,
// which is the component for one of its script blocks.
func (r *scanRun) runAnalyzers(program *rule.Program, file *ast.SourceFile, reportedFile string, result *fileResult, step func(fileStep)) {
	for _, pillar := range r.request.Pillars {
		analyzer := rule.AnalyzerFor(pillar)
		if analyzer == nil {
			continue
		}
		findings, failure := analyzeFile(analyzer, r.scan, program, file)
		if failure != "" {
			skipped := protocol.SkippedFile{File: reportedFile, Reason: failure}
			note := fmt.Sprintf("The %s analysis of %s failed (%s). Skipped that file for that analyzer.", pillar, r.scan.RelativeToWorkingDirectory(reportedFile), failure)
			next := fileStep{skipped: &skipped, note: note}
			if r.request.SeparatesAnalyzerSkips {
				next.pillar = pillar
			}
			step(next)
			continue
		}
		findings = r.scan.Allowed(findings)
		if len(findings) == 0 {
			continue
		}
		result.groups = append(result.groups, protocol.FindingGroup{File: file.FileName(), Analyzer: pillar, Findings: findings})
	}
}

// mergeResults puts the results on the outcome and their notes on the job's program in input order, as the serial
// scan records them. The shards of one program each print a note a memoized computation makes, where the serial scan
// prints it once; Node prints each distinct line once, so a repeated plain line is dropped when there were shards.
// A shard that did not see the file that first claimed a key claims it again, so a claimed finding is dropped when an
// earlier file claimed its key.
func mergeResults(program *rule.Program, results []fileResult, outcome *protocol.Outcome, shards int) []protocol.Plan {
	var plans []protocol.Plan
	findingCount := 0
	unresolved := jskit.NewSet[string]()
	printed := map[string]bool{}
	claimed := map[any]bool{}
	for _, result := range results {
		result.groups = withoutClaimed(result.groups, claimed)
		for _, key := range result.claims {
			claimed[key] = true
		}
		for _, step := range result.steps {
			recordNotes(program, step.notes, printed, shards > 1)
			if step.skipped == nil {
				continue
			}
			if step.pillar != "" {
				outcome.AnalyzerSkips[step.pillar] = recordSkippedFile(outcome.AnalyzerSkips[step.pillar], *step.skipped, program, step.note)
			} else {
				outcome.SkippedFiles = recordSkippedFile(outcome.SkippedFiles, *step.skipped, program, step.note)
			}
		}
		if result.unparsed != nil {
			result.unparsed.Unparsed.NoteAt = program.NoteCount()
			outcome.SkippedFiles = append(outcome.SkippedFiles, *result.unparsed)
		}
		for _, name := range result.unresolved {
			unresolved.Add(name)
		}
		for _, group := range result.groups {
			plans = appendPlans(plans, group.Findings, findingCount)
			findingCount += len(group.Findings)
			outcome.Groups = append(outcome.Groups, group)
		}
		if result.scanned != "" {
			outcome.Scanned = append(outcome.Scanned, result.scanned)
		}
	}
	outcome.UnresolvedPackages = unresolved.Values()
	return plans
}

// appendPlans adds the fix plans of findings, the first of which is the outcome's finding number first.
func appendPlans(plans []protocol.Plan, findings []*rule.Finding, first int) []protocol.Plan {
	for index, finding := range findings {
		if finding.Plans != nil {
			plans = append(plans, protocol.Plan{Finding: first + index, Plans: finding.Plans})
		}
	}
	return plans
}

// recordNotes puts one step's notes on the program. printed holds the plain lines of the earlier steps, which
// dropRepeated leaves out.
func recordNotes(program *rule.Program, notes []rule.Note, printed map[string]bool, dropRepeated bool) {
	for _, note := range notes {
		switch {
		case note.Key != "":
			program.NoteOnce(note.Key, note.Line)
		case dropRepeated && printed[note.Line]:
		default:
			program.Note(note.Line)
			printed[note.Line] = true
		}
	}
}

// withoutClaimed drops the findings whose key an earlier file claimed, and a group left without findings.
func withoutClaimed(groups []protocol.FindingGroup, claimed map[any]bool) []protocol.FindingGroup {
	if len(claimed) == 0 {
		return groups
	}
	kept := groups[:0:0]
	for _, group := range groups {
		group.Findings = unclaimedFindings(group.Findings, claimed)
		if len(group.Findings) > 0 {
			kept = append(kept, group)
		}
	}
	return kept
}

func unclaimedFindings(findings []*rule.Finding, claimed map[any]bool) []*rule.Finding {
	return slices.DeleteFunc(slices.Clone(findings), func(finding *rule.Finding) bool {
		return finding.Claim != nil && claimed[finding.Claim]
	})
}
