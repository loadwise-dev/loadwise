package engine

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"runtime"
	"runtime/debug"
	"sync"
	"time"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/bundled"
	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/internal/tspath"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/protocol"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

// unparsedFilesVersion is the protocol version from which Node classifies the files that do not parse.
const unparsedFilesVersion = 2

// TypeScriptVersion is the compiler version of the pinned typescript-go commit, for the hello reply.
var TypeScriptVersion = core.Version()

// scanRun is the state of one request.
type scanRun struct {
	request *protocol.Request
	scan    *rule.Scan
	fs      *scanFS
	libPath string
	parses  *sharedParses
	output  *bufio.Writer
	mutex   sync.Mutex
}

// Hello describes the binary: protocol version, compiler version and what is ported.
func Hello() *protocol.Reply {
	return &protocol.Reply{
		Kind:       "hello",
		Version:    protocol.Version,
		TypeScript: TypeScriptVersion,
		Rules:      rule.PortedRules(),
		Units:      rule.PortedUnits(),
	}
}

// Run answers one request: a hello line, one outcome or error line per job as each finishes, then a done line.
func Run(request *protocol.Request, output io.Writer) error {
	if request.Version < protocol.OldestVersion || request.Version > protocol.Version {
		return fmt.Errorf("the CLI speaks engine protocol %d and this binary speaks %d; rebuild the engine", request.Version, protocol.Version)
	}
	if err := rule.Verify(); err != nil {
		return err
	}
	start := time.Now()
	run := &scanRun{
		request: request,
		fs:      newDiskScanFS(),
		libPath: bundled.LibPath(),
		parses:  &sharedParses{},
		output:  bufio.NewWriterSize(output, 1<<16),
	}
	currentDirectory := tspath.NormalizeSlashes(request.CurrentDirectory)
	run.scan = &rule.Scan{
		CurrentDirectory: currentDirectory,
		FS:               run.fs,
		Policy:           policyOf(request.Policy, run.fs, currentDirectory),
		ReviewFixes:      request.ReviewFixes,
		Snapshot:         request.Snapshot,
		SQLParser:        request.SQLParser,
	}
	run.fs.scan = run.scan
	if request.Only != nil {
		run.scan.OnlyUnits = setOf(request.Only.Units)
		run.scan.OnlyRules = setOf(request.Only.Rules)
	}
	run.send(Hello())

	concurrency := request.Concurrency
	if concurrency <= 0 {
		concurrency = max(runtime.GOMAXPROCS(0)/2, 1)
	}
	slots := make(chan struct{}, concurrency)
	var wait sync.WaitGroup
	// Largest first, as the worker pool schedules: the longest program then bounds the scan instead of trailing it.
	for _, index := range largestFirst(request.Jobs) {
		job := &request.Jobs[index]
		wait.Add(1)
		slots <- struct{}{}
		go func() {
			defer wait.Done()
			defer func() { <-slots }()
			run.send(run.runJob(job))
		}()
	}
	wait.Wait()
	if len(request.Standalone) > 0 {
		run.send(run.standaloneReply())
	}
	run.send(&protocol.Reply{Kind: "done", Timings: &protocol.Timings{
		WallMs:    milliseconds(time.Since(start)),
		Parses:    run.parses.parsed.Load(),
		FileLoads: run.parses.requests.Load(),
	}})
	return run.output.Flush()
}

func setOf(names []string) map[string]bool {
	if len(names) == 0 {
		return nil
	}
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

func policyOf(portable *protocol.Policy, fileSystem vfs.FS, currentDirectory string) *rule.Policy {
	if portable == nil {
		return nil
	}
	return &rule.Policy{
		Data:      portable.Data,
		Functions: setOf(portable.Functions),
		Settings:  newRuleSettings(portable, fileSystem, currentDirectory),
	}
}

func largestFirst(jobs []protocol.Job) []int {
	order := make([]int, len(jobs))
	for index := range order {
		order[index] = index
	}
	for left := 1; left < len(order); left++ {
		for right := left; right > 0 && jobs[order[right]].SourceBytes > jobs[order[right-1]].SourceBytes; right-- {
			order[right], order[right-1] = order[right-1], order[right]
		}
	}
	return order
}

func (r *scanRun) send(reply *protocol.Reply) {
	encoded, err := json.Marshal(reply)
	if err != nil {
		index := -1
		if reply.Outcome != nil {
			index = reply.Outcome.Index
		}
		encoded, _ = json.Marshal(&protocol.Reply{Kind: "error", Index: &index, Message: "the engine could not encode a reply: " + err.Error()})
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.output.Write(encoded)
	r.output.WriteByte('\n')
	r.output.Flush()
}

// runJob loads and scans one program. A failure the TypeScript engine would throw becomes an error reply.
func (r *scanRun) runJob(job *protocol.Job) (reply *protocol.Reply) {
	start := time.Now()
	defer func() {
		if failure := recover(); failure != nil {
			reply = &protocol.Reply{
				Kind:    "error",
				Index:   &job.Index,
				Message: fmt.Sprintf("the Go engine failed on program %d: %v", job.Index, failure),
				Stderr:  []string{string(debug.Stack())},
			}
		}
	}()
	loaded, err := r.load(job)
	if err != nil {
		return &protocol.Reply{Kind: "error", Index: &job.Index, Message: err.Error()}
	}
	defer loaded.release()
	rulesStart := time.Now()
	outcome, plans, err := r.scanProgram(loaded)
	if err != nil {
		return &protocol.Reply{Kind: "error", Index: &job.Index, Message: err.Error(), Stderr: loaded.program.TakeNotes()}
	}
	return &protocol.Reply{
		Kind:    "outcome",
		Outcome: outcome,
		Plans:   plans,
		Inputs:  loaded.fs.inputs(),
		Stderr:  loaded.program.TakeNotes(),
		Timings: &protocol.Timings{
			ConfigMs: loaded.configMs,
			BuildMs:  loaded.buildMs,
			BindMs:   loaded.bindMs,
			RulesMs:  milliseconds(time.Since(rulesStart)),
			WallMs:   milliseconds(time.Since(start)),
		},
	}
}

// scanProgram is scanProgram of lib/performance/program-scan.ts: every analyzer on every input file, in input order.
// Parts that are not ported yet are marked TODO with the unit that owns them (go-port-inventory.json).
func (r *scanRun) scanProgram(loaded *loadedProgram) (*protocol.Outcome, []protocol.Plan, error) {
	job := loaded.job
	program := loaded.program
	outcome := &protocol.Outcome{
		Index:              job.Index,
		Groups:             []protocol.FindingGroup{},
		Scanned:            []string{},
		UnresolvedPackages: []string{},
		SkippedFiles:       []protocol.SkippedFile{},
		AnalyzerSkips:      map[string][]protocol.SkippedFile{},
		SchemaUses:         []json.RawMessage{},
		EmailRoutes:        []json.RawMessage{},
		ToolingFunctions:   []json.RawMessage{},
		ModelUsage:         []json.RawMessage{},
	}
	var plans []protocol.Plan
	findingCount := 0
	if err := checkOptions(program); err != nil {
		return nil, nil, err
	}
	unresolvedPackages := jskit.NewSet[string]()
	// runAnalyzers is runAnalyzers: every analyzer of the request on the file. A failure is recorded against
	// reportedFile, which is the component for one of its script blocks.
	runAnalyzers := func(file *ast.SourceFile, reportedFile string) {
		for _, pillar := range r.request.Pillars {
			analyzer := rule.AnalyzerFor(pillar)
			if analyzer == nil {
				continue
			}
			findings, failure := analyzeFile(analyzer, r.scan, program, file)
			if failure != "" {
				skipped := protocol.SkippedFile{File: reportedFile, Reason: failure}
				note := fmt.Sprintf("The %s analysis of %s failed (%s). Skipped that file for that analyzer.", pillar, r.scan.RelativeToWorkingDirectory(reportedFile), failure)
				if r.request.SeparatesAnalyzerSkips {
					outcome.AnalyzerSkips[pillar] = recordSkippedFile(outcome.AnalyzerSkips[pillar], skipped, program, note)
				} else {
					outcome.SkippedFiles = recordSkippedFile(outcome.SkippedFiles, skipped, program, note)
				}
				continue
			}
			findings = r.scan.Allowed(findings)
			if len(findings) == 0 {
				continue
			}
			for _, finding := range findings {
				if finding.Plans != nil {
					plans = append(plans, protocol.Plan{Finding: findingCount, Plans: finding.Plans})
				}
				findingCount++
			}
			outcome.Groups = append(outcome.Groups, protocol.FindingGroup{File: file.FileName(), Analyzer: pillar, Findings: findings})
		}
	}
	seen := map[*ast.SourceFile]bool{}
	for _, input := range job.Inputs {
		if !isSourceInput(input) {
			continue
		}
		file := program.TS.GetSourceFile(input)
		if file == nil {
			return nil, nil, fmt.Errorf("Unable to load source: %s", input)
		}
		if seen[file] {
			continue
		}
		if component, isScript := componentOfScript(file.FileName()); isScript {
			// addComponentScriptFindings: the markup pass counts the component, so its script is not a scanned file.
			if !skippedComponentScript(outcome, program, file, component) {
				collectUnresolvedPackages(program, file, unresolvedPackages)
				runAnalyzers(file, component)
			}
			continue
		}
		if unparsed := unparsedFile(program, file); unparsed != nil {
			r.recordUnparsedFile(outcome, program, file, unparsed)
			continue
		}
		collectUnresolvedPackages(program, file, unresolvedPackages)
		runAnalyzers(file, file.FileName())
		outcome.Scanned = append(outcome.Scanned, file.FileName())
		seen[file] = true
	}
	outcome.UnresolvedPackages = unresolvedPackages.Values()
	return outcome, plans, nil
}

// recordSkippedFile is recordSkippedFile of lib/shared/reporting/coverage-notes.ts: a skipped file is listed and
// noted once.
func recordSkippedFile(skippedFiles []protocol.SkippedFile, skipped protocol.SkippedFile, program *rule.Program, note string) []protocol.SkippedFile {
	for _, recorded := range skippedFiles {
		if recorded.File == skipped.File && recorded.Reason == skipped.Reason {
			return skippedFiles
		}
	}
	program.Note("Note: " + note)
	return append(skippedFiles, skipped)
}

// recordUnparsedFile lists a file that does not parse. Node classifies it (lib/shared/reporting/flow-skips.ts) and
// prints its note where the reply's stderr lines stood when the file was reached. A CLI of protocol 1 has no such
// step, so for it the file is listed and noted as one that is neither Flow-typed nor a test file.
func (r *scanRun) recordUnparsedFile(outcome *protocol.Outcome, program *rule.Program, file *ast.SourceFile, unparsed *protocol.Unparsed) {
	skipped := protocol.SkippedFile{File: file.FileName(), Reason: unparsed.Reasons[0]}
	if r.request.Version < unparsedFilesVersion {
		outcome.SkippedFiles = recordSkippedFile(outcome.SkippedFiles, skipped, program, skipped.Reason+" Skipped that file, which does not parse.")
		return
	}
	unparsed.NoteAt = program.NoteCount()
	skipped.Unparsed = unparsed
	outcome.SkippedFiles = append(outcome.SkippedFiles, skipped)
}

// analyzeFile runs one analyzer on one file. A panic is the counterpart of an analyzer that throws: the file is
// skipped for that analyzer and the scan goes on.
func analyzeFile(analyzer *rule.Analyzer, scan *rule.Scan, program *rule.Program, file *ast.SourceFile) (findings []*rule.Finding, failure string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			findings = nil
			failure = fmt.Sprint(recovered)
			if blocked, isSkeleton := recovered.(rule.NotPortedError); isSkeleton {
				program.Note(fmt.Sprintf("loadwise-engine: blocked: %s (the %s analyzer on %s)", blocked.Error(), analyzer.Pillar, file.FileName()))
				return
			}
			program.Note(fmt.Sprintf("loadwise-engine: panic in the %s analyzer on %s: %v\n%s", analyzer.Pillar, file.FileName(), recovered, debug.Stack()))
		}
	}()
	context := rule.NewContext(scan, program, file, analyzer.Pillar)
	analyzer.AnalyzeFile(context)
	return context.Findings(), ""
}

// inputs lists what the job read, probed, listed and resolved, with the digests the outcome cache validates.
func (fileSystem *jobFS) inputs() *protocol.Inputs {
	fileSystem.mutex.Lock()
	defer fileSystem.mutex.Unlock()
	inputs := &protocol.Inputs{Files: [][2]string{}, Listings: [][2]string{}, Realpaths: [][2]string{}}
	for _, path := range sortedKeys(fileSystem.read) {
		inputs.Files = append(inputs.Files, [2]string{path, fileSystem.content(path).digest})
	}
	for _, path := range sortedKeys(fileSystem.probed) {
		if _, read := fileSystem.read[path]; !read {
			inputs.Files = append(inputs.Files, [2]string{path, ""})
		}
	}
	for _, path := range sortedKeys(fileSystem.listed) {
		inputs.Listings = append(inputs.Listings, [2]string{path, fileSystem.listingDigest(path)})
	}
	links := make(map[string]struct{}, len(fileSystem.linked))
	for path := range fileSystem.linked {
		links[path] = struct{}{}
	}
	for _, path := range sortedKeys(links) {
		inputs.Realpaths = append(inputs.Realpaths, [2]string{path, fileSystem.linked[path]})
	}
	return inputs
}
