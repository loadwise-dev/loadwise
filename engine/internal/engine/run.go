package engine

import (
	"bufio"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"runtime"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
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
	watch   *inputWatch
	libPath string
	parses  *sharedParses
	listed  listedNames
	// sink receives each reply; it is safe for concurrent use.
	sink func(*protocol.Reply)
	// aborted reports whether the caller's output stream has failed.
	aborted func() bool
}

// Hello describes the binary: protocol version, compiler version and what is ported.
func Hello() *protocol.Reply {
	return &protocol.Reply{
		Kind:       "hello",
		Version:    protocol.Version,
		TypeScript: TypeScriptVersion,
		Rules:      rule.PortedRules(),
		Units:      rule.PortedUnits(),
		ScanKinds:  ScanKinds(),
	}
}

// Run answers one request: a hello line, one outcome or error line per job as each finishes, then a done line.
// Jobs can run concurrently within a request. Calls to Run and RunFixtures must not overlap in a process
// because each scan kind scopes the process-wide Git permission to its handler.
func Run(request *protocol.Request, output io.Writer) error {
	buffered := bufio.NewWriterSize(output, 1<<16)
	var mutex sync.Mutex
	var writeFailed atomic.Bool
	var writeErr error
	recordWriteErr := func(err error) {
		writeFailed.Store(true)
		if writeErr == nil {
			writeErr = err
		}
	}
	send := func(reply *protocol.Reply) {
		if writeFailed.Load() {
			return
		}
		encoded, err := json.Marshal(reply)
		if err != nil {
			index := -1
			if reply.Outcome != nil {
				index = reply.Outcome.Index
			}
			encoded, _ = json.Marshal(&protocol.Reply{Kind: "error", Index: &index, Message: "the engine could not encode a reply: " + err.Error()})
		}
		mutex.Lock()
		defer mutex.Unlock()
		if writeFailed.Load() {
			return
		}
		if _, err := buffered.Write(encoded); err != nil {
			recordWriteErr(err)
			return
		}
		if err := buffered.WriteByte('\n'); err != nil {
			recordWriteErr(err)
			return
		}
		if err := buffered.Flush(); err != nil {
			recordWriteErr(err)
		}
	}
	if err := runRequestWithAbort(request, newDiskScanFS(), &sharedParses{}, send, writeFailed.Load); err != nil {
		return err
	}
	mutex.Lock()
	defer mutex.Unlock()
	if writeErr != nil {
		return writeErr
	}
	return buffered.Flush()
}

// runRequest answers request over fileSystem and parses, handing each reply to send as it is ready. send may be
// called from several goroutines at once.
func runRequest(request *protocol.Request, fileSystem *scanFS, parses *sharedParses, send func(*protocol.Reply)) error {
	return runRequestWithAbort(request, fileSystem, parses, send, nil)
}

func runRequestWithAbort(request *protocol.Request, fileSystem *scanFS, parses *sharedParses, send func(*protocol.Reply), aborted func() bool) error {
	if aborted == nil {
		aborted = func() bool { return false }
	}
	if request.Version < protocol.OldestVersion || request.Version > protocol.Version {
		return fmt.Errorf("the CLI speaks engine protocol %d and this binary speaks %d; rebuild the engine", request.Version, protocol.Version)
	}
	if err := rule.Verify(); err != nil {
		return err
	}
	start := time.Now()
	run := &scanRun{
		request: request,
		fs:      fileSystem,
		libPath: bundled.LibPath(),
		parses:  parses,
		sink:    send,
		aborted: aborted,
	}
	if len(request.Scans) > 0 && request.Version < protocol.ScansVersion {
		return fmt.Errorf("the request names scans, which need engine protocol %d; it speaks %d", protocol.ScansVersion, request.Version)
	}
	run.scan = run.newScan(request, run.fs)
	run.listed = listedNamesOf(request.Jobs, run.scan.CurrentDirectory, run.fs.UseCaseSensitiveFileNames())
	run.send(Hello())

	slots := make(chan struct{}, run.concurrency())
	var wait sync.WaitGroup
	var lastOutcomeMutex sync.Mutex
	var lastOutcome *protocol.Reply
	// Largest first, as the worker pool schedules: the longest program then bounds the scan instead of trailing it.
	for _, index := range largestFirst(request.Jobs) {
		if run.aborted() {
			break
		}
		job := &request.Jobs[index]
		slots <- struct{}{}
		wait.Go(func() {
			defer func() { <-slots }()
			if run.aborted() {
				return
			}
			reply := run.runJob(job)
			if reply.Kind != "outcome" {
				run.send(reply)
				return
			}
			// Hold back the most recent outcome until all jobs finish so modelUsage
			// is drained once without concurrent jobs stealing or dropping each other's records.
			lastOutcomeMutex.Lock()
			previous := lastOutcome
			lastOutcome = reply
			lastOutcomeMutex.Unlock()
			if previous != nil {
				run.send(previous)
			}
		})
	}
	wait.Wait()
	modelUsage := takeModelUsage(request.Pillars)
	if lastOutcome != nil {
		lastOutcome.Outcome.ModelUsage = append(lastOutcome.Outcome.ModelUsage, modelUsage...)
		if !run.aborted() {
			run.send(lastOutcome)
		}
	}
	if !run.aborted() && len(request.Standalone) > 0 {
		run.send(run.standaloneReply())
	}
	for index := range request.Scans {
		if run.aborted() {
			break
		}
		run.send(run.runScanKind(&request.Scans[index]))
	}
	if run.aborted() {
		return nil
	}
	run.send(&protocol.Reply{Kind: "done", ObservedInputs: run.watch.snapshot(), Timings: &protocol.Timings{
		WallMs:    milliseconds(time.Since(start)),
		Parses:    run.parses.parsed.Load(),
		FileLoads: run.parses.requests.Load(),
	}})
	return nil
}

// concurrency is how many programs or standalone files the request checks at once.
func (r *scanRun) concurrency() int {
	if r.request.Concurrency > 0 {
		return r.request.Concurrency
	}
	return runtime.GOMAXPROCS(0)
}

// newScan is the scan a request's programs share, or the scan one scan kind runs in, over the file system that kind
// reads through. Each carries the services of the request.
func (r *scanRun) newScan(request *protocol.Request, fileSystem *scanFS) *rule.Scan {
	if request.WatchInputs && r.watch == nil {
		r.watch = &inputWatch{}
	}
	fileSystem.watch = r.watch
	fileSystem.omitInputs = request.OmitInputs
	currentDirectory := tspath.NormalizeSlashes(request.CurrentDirectory)
	scan := &rule.Scan{
		CurrentDirectory: currentDirectory,
		CheckedDirectory: tspath.NormalizeSlashes(request.CheckedDirectory),
		ProgramCount:     len(request.Jobs),
		FS:               fileSystem,
		Policy:           policyOf(request.Policy, fileSystem, currentDirectory),
		ReviewFixes:      request.ReviewFixes,
		Snapshot:         request.Snapshot,
		SQLParser:        request.SQLParser,

		SharesDiskAnswers: request.OmitInputs,
		ProofOnlyRules:    request.ProofOnlyRules,
	}
	if r.parses != nil {
		scan.Functions = r.parses.functions
	}
	fileSystem.scan = scan
	if request.Only != nil {
		scan.OnlyUnits = setOf(request.Only.Units)
		scan.OnlyRules = setOf(request.Only.Rules)
	}
	scan.Skip(request.SkipRules)
	scanservice.Install(scan, servicesOf(request))
	return scan
}

// servicesOf is what the request hands the rules beyond its jobs: the package root and the parsed documents.
func servicesOf(request *protocol.Request) *scanservice.Services {
	services := scanservice.New(tspath.NormalizeSlashes(request.PackageRoot))
	for _, document := range request.Documents {
		services.AddDocument(document.Kind, tspath.NormalizeSlashes(document.File), document.Document)
	}
	return services
}

// withNotes puts a program's notes on a reply in the shape the request's version reads: keyed notes from version 3,
// plain lines before it.
func (r *scanRun) withNotes(reply *protocol.Reply, notes []rule.Note) *protocol.Reply {
	if r.request.Version < protocol.NotesVersion {
		for _, note := range notes {
			reply.Stderr = append(reply.Stderr, note.Line)
		}
		return reply
	}
	for _, note := range notes {
		reply.Notes = append(reply.Notes, protocol.Note{Key: note.Key, Line: note.Line})
	}
	return reply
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
	slices.SortStableFunc(order, func(left, right int) int {
		return cmp.Compare(jobs[right].SourceBytes, jobs[left].SourceBytes)
	})
	return order
}

func (r *scanRun) send(reply *protocol.Reply) {
	r.sink(reply)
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
		_, invalidConfig := err.(invalidConfigError)
		failure := &protocol.Reply{Kind: "error", Index: &job.Index, Message: err.Error(), InvalidConfig: invalidConfig}
		return r.withNotes(failure, loaded.program.TakeKeyedNotes())
	}
	return r.withNotes(&protocol.Reply{
		Kind:    "outcome",
		Outcome: outcome,
		Plans:   plans,
		Inputs:  loaded.fs.inputs(),
		Timings: &protocol.Timings{
			ConfigMs: loaded.configMs,
			BuildMs:  loaded.buildMs,
			BindMs:   loaded.bindMs,
			RulesMs:  milliseconds(time.Since(rulesStart)),
			WallMs:   milliseconds(time.Since(start)),
		},
	}, loaded.program.TakeKeyedNotes())
}

// scanProgram runs every analyzer on every input file, in input order. Parts that are not ported yet are marked TODO
// with the unit that owns them (go-port-inventory.json).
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
		EmailRoutes:        []json.RawMessage{},
		ModelUsage:         []json.RawMessage{},
	}
	inputs := programInputs(job, program, outcome)
	if err := checkOptions(program, outcome.SkippedFiles); err != nil {
		return nil, nil, err
	}
	if job.RecordsEmails {
		collections.RecordEmailUses(program.TS, func(file string, route *string) {
			pair, _ := json.Marshal([2]any{file, route})
			outcome.EmailRoutes = append(outcome.EmailRoutes, pair)
		})
	}
	outcome.SchemaUses = startSchemaTooling(job, program)
	// Every analyzer on every input, in shards when the program is large (program_shards.go).
	results, taintHits := r.analyzeInputs(loaded, inputs)
	plans := mergeResults(program, results, outcome, len(taintHits))
	outcome.ToolingFunctions = toolingFunctionEntries(results)
	if totals, reached := taintpath.ShardTaintTotals(taintHits...); reached {
		outcome.TaintTotals, _ = json.Marshal(struct {
			CallDepth   int `json:"callDepth"`
			HelperSize  int `json:"helperSize"`
			CallSiteCap int `json:"callSiteCap"`
		}{totals.CallDepth, totals.HelperSize, totals.CallSiteCap})
	}
	return outcome, plans, nil
}

func takeModelUsage(pillars []string) []json.RawMessage {
	var usage []json.RawMessage
	for _, pillar := range pillars {
		if analyzer := rule.AnalyzerFor(pillar); analyzer != nil && analyzer.TakeModelUsage != nil {
			usage = append(usage, analyzer.TakeModelUsage()...)
		}
	}
	return usage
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
	analyzer.AnalyzeWithIDPeers(context)
	return context.Findings(), ""
}

// inputs lists what the job read, probed, listed and resolved, with the digests the outcome cache validates.
func (fileSystem *jobFS) inputs() *protocol.Inputs {
	if fileSystem.omitInputs {
		return nil
	}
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
