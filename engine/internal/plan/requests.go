package plan

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

// programRequest is runPlannedPrograms and engineRequest of go-engine.ts for the jobs of one runPending. It returns
// the jobs the request holds: the parts of a split program take its place, in order.
func (run *sourceRun) programRequest(jobs []*programJob) (*protocol.Request, []*programJob) {
	started := time.Now()
	defer func() { run.timings.Marshal += time.Since(started) }()
	var workers int
	if allProgramPlanningPillars(run.pillars) {
		jobs, workers = planGoPrograms(jobs, run.concurrency, run.pillars, run.resources)
	} else {
		sizes := make([]int, len(jobs))
		for index, job := range jobs {
			sizes[index] = job.sourceBytes
		}
		workers = goWorkerCount(run.concurrency, sizes, run.resources)
	}
	input := lwconfig.SourcePolicyInputFor(run.check, run.source.Commands, run.source.Directory)
	// The security analyzer skips what --min-impact hides, and only `loadwise sec` hands it the flag.
	if run.securityAlone() && run.check.Values.MinImpact != nil {
		input.MinImpact = *run.check.Values.MinImpact
	}
	policy, err := lwconfig.SourcePolicy(input)
	if err != nil {
		throw(err.Error())
	}
	policyJSON := jskit.JSONStringify(policy)
	// The standalone security checker never requests fixes that need review.
	fix := run.check.Standalone != nil && run.check.Standalone.Fix
	// The engine still counts files after an analyzer fails. Keep skips per analyzer
	// so even a single checker can subtract them. Preserve the legacy plan dump.
	request := &protocol.Request{
		Version: engineProtocolVersion, Concurrency: max(1, workers), OmitInputs: true,
		CurrentDirectory: run.cwd, CheckedDirectory: run.check.Directory, Pillars: append([]string{}, run.pillars...),
		ReviewFixes:            (run.check.Format != "text" || fix) && !run.securityAlone(),
		SeparatesAnalyzerSkips: run.options.Engine != nil || run.sharedPillars,
		SQLParser:              true, PackageRoot: run.options.PackageRoot, Only: onlyFilter(run.getenv),
		SkipRules: run.skipRules(),
	}
	if run.options.Engine == nil {
		run.request = run.dumpProgram(request, policyJSON, jobs)
		return nil, jobs
	}
	if len(request.SkipRules) != 0 && request.Only == nil {
		request.ProofOnlyRules = lwconfig.ProofOnlyRules(run.check, run.getenv)
	}
	if err := json.Unmarshal([]byte(policyJSON), &request.Policy); err != nil {
		stopDefect("a program policy (%v)", err)
	}
	if standalone := run.check.Standalone; standalone != nil {
		request.Snapshot = standalone.Snapshot
	}
	request.Jobs = make([]protocol.Job, len(jobs))
	for index, job := range jobs {
		request.Jobs[index] = job.engineJob()
	}
	return request, jobs
}

// --dump-plan preserves the Node request's field order and raw settings.
func (run *sourceRun) dumpProgram(request *protocol.Request, policyJSON string, jobs []*programJob) string {
	w := &jsonWriter{}
	w.Grow(estimatedSize(jobs))
	w.beginObject()
	w.key("version")
	w.integer(request.Version)
	w.key("concurrency")
	w.integer(request.Concurrency)
	w.key("omitInputs")
	w.boolean(request.OmitInputs)
	w.key("currentDirectory")
	w.str(request.CurrentDirectory)
	w.key("pillars")
	w.strings(request.Pillars)
	w.key("policy")
	w.raw(policyJSON)
	w.key("reviewFixes")
	w.boolean(request.ReviewFixes)
	w.key("separatesAnalyzerSkips")
	w.boolean(request.SeparatesAnalyzerSkips)
	writeSnapshot(w, run.check)
	w.key("sqlParser")
	w.boolean(request.SQLParser)
	w.key("packageRoot")
	w.str(request.PackageRoot)
	writeOnlyFilter(w, request.Only)
	if rules := request.SkipRules; len(rules) > 0 {
		w.key("skipRules")
		w.strings(rules)
	}
	w.key("jobs")
	w.beginArray()
	for _, job := range jobs {
		writeJob(w, job)
	}
	w.endArray()
	w.endObject()
	return w.String()
}

// normalizeJob rewrites paths in place. The planner may share the same slices
// with other jobs or need the original spelling when merging their outcomes.
func (job *programJob) engineJob() protocol.Job {
	result := protocol.Job{
		Index: job.index, Config: job.config,
		Roots: append([]string{}, job.roots...), Inputs: append([]string{}, job.inputs...),
		WorkspacePackages: append([][2]string{}, job.workspacePackages...),
		VirtualScripts:    append([][2]string{}, job.virtualScripts...),
		SharesLibs:        job.sharesLibs, RecordsSchemaToolingFiles: job.recordsSchemaToolingFiles,
		EnablesSchemaTooling: job.enablesSchemaTooling, RecordsEmails: job.recordsEmails,
		SourceBytes: job.sourceBytes,
	}
	if err := json.Unmarshal([]byte(job.settings), &result.Settings); err != nil {
		stopDefect("program settings (%v)", err)
	}
	return result
}

func estimatedSize(jobs []*programJob) int {
	size := 4096
	for _, job := range jobs {
		size += 256 + len(job.settings)
		for _, root := range job.roots {
			size += len(root) + 4
		}
		for _, input := range job.inputs {
			size += len(input) + 4
		}
		for _, script := range job.virtualScripts {
			size += len(script[0]) + len(script[1]) + 16
		}
	}
	return size
}

func writeJob(w *jsonWriter, job *programJob) {
	w.beginObject()
	w.key("index")
	w.integer(job.index)
	if job.config != "" {
		w.key("config")
		w.str(job.config)
	}
	w.key("roots")
	w.strings(job.roots)
	w.key("inputs")
	w.strings(job.inputs)
	w.key("settings")
	w.raw(job.settings)
	w.key("workspacePackages")
	w.pairs(job.workspacePackages)
	w.key("virtualScripts")
	w.pairs(job.virtualScripts)
	w.key("sharesLibs")
	w.boolean(job.sharesLibs)
	w.key("recordsSchemaToolingFiles")
	w.boolean(job.recordsSchemaToolingFiles)
	w.key("enablesSchemaTooling")
	w.boolean(job.enablesSchemaTooling)
	w.key("recordsEmails")
	w.boolean(job.recordsEmails)
	w.key("sourceBytes")
	w.integer(job.sourceBytes)
	w.endObject()
}

// onlyFilter limits the engine to the porting units and rules the parity harness requests.
func onlyFilter(getenv func(string) string) *protocol.Only {
	units, rules := listed(getenv(onlyEngineUnitsVariable)), listed(getenv(onlyEngineRulesVariable))
	if len(units) == 0 && len(rules) == 0 {
		return nil
	}
	return &protocol.Only{Units: units, Rules: rules}
}

func writeOnlyFilter(w *jsonWriter, filter *protocol.Only) {
	if filter == nil {
		return
	}
	w.key("only")
	w.beginObject()
	w.key("units")
	w.strings(filter.Units)
	w.key("rules")
	w.strings(filter.Rules)
	w.endObject()
}

func listed(value string) []string {
	names := []string{}
	for _, name := range strings.Split(value, ",") {
		if name = strings.TrimSpace(name); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// scanOrigin is what every scan request says about the run that sends it.
type scanOrigin struct {
	cwd         string
	checked     string
	packageRoot string
	getenv      func(string) string
}

func (origin scanOrigin) request(kind string, payload func(*jsonWriter)) *protocol.Request {
	w := &jsonWriter{}
	payload(w)
	return &protocol.Request{
		Version: engineProtocolVersion, CurrentDirectory: origin.cwd, CheckedDirectory: origin.checked,
		Pillars: []string{}, OmitInputs: true, PackageRoot: origin.packageRoot,
		Only: onlyFilter(origin.getenv), Jobs: []protocol.Job{},
		Scans: []protocol.ScanRequest{{Kind: kind, Payload: json.RawMessage(w.String())}},
	}
}

// dumpScan retains the order and empty arrays expected by --dump-plan.
func dumpScan(request *protocol.Request) string {
	w := &jsonWriter{}
	w.beginObject()
	w.key("version")
	w.integer(request.Version)
	w.key("currentDirectory")
	w.str(request.CurrentDirectory)
	w.key("pillars")
	w.strings(request.Pillars)
	w.key("omitInputs")
	w.boolean(request.OmitInputs)
	w.key("packageRoot")
	w.str(request.PackageRoot)
	writeOnlyFilter(w, request.Only)
	w.key("jobs")
	w.strings(nil)
	w.key("scans")
	w.beginArray()
	w.beginObject()
	w.key("kind")
	w.str(request.Scans[0].Kind)
	w.key("payload")
	w.raw(string(request.Scans[0].Payload))
	w.endObject()
	w.endArray()
	if request.Documents != nil {
		w.key("documents")
		w.beginArray()
		for _, parsed := range request.Documents {
			w.beginObject()
			w.key("kind")
			w.str(parsed.Kind)
			w.key("file")
			w.str(parsed.File)
			w.key("document")
			w.raw(string(parsed.Document))
			w.endObject()
		}
		w.endArray()
	}
	w.endObject()
	return w.String()
}

// markupRequest is scanMarkupInGo of engine-markup.ts for markup files discovery planned.
func (run *sourceRun) markupRequest(markup *workspace.MarkupPayload) (*protocol.Request, error) {
	started := time.Now()
	defer func() { run.timings.Marshal += time.Since(started) }()
	type document struct{ file, text string }
	documents := []document{}
	// planMarkupFiles keeps only the files isScanned accepts.
	files := markup.Files
	if scanned := run.scanFilter(); scanned != nil && !markup.Explicit {
		files = []string{}
		for _, file := range markup.Files {
			if scanned(file) {
				files = append(files, file)
			}
		}
	}
	origin := scanOrigin{cwd: run.cwd, checked: run.check.Directory, packageRoot: run.options.PackageRoot, getenv: run.getenv}
	request := origin.request("markup", func(w *jsonWriter) {
		w.beginObject()
		w.key("mode")
		w.str(markup.Mode)
		w.key("files")
		w.strings(files)
		w.key("astroSources")
		w.beginObject()
		for _, file := range files {
			if source, ok := markup.AstroSources[file]; ok {
				w.key(file)
				w.str(source)
				documents = append(documents, document{file: file, text: source})
			}
		}
		w.endObject()
		w.key("astroErrors")
		w.beginObject()
		for _, file := range files {
			if message, ok := markup.AstroErrors[file]; ok {
				w.key(file)
				w.str(message)
			}
		}
		w.endObject()
		w.endObject()
	})
	request.Documents = make([]protocol.ParsedDocument, 0, len(documents))
	for _, parsed := range documents {
		encoded := json.RawMessage(defaultAstroDocumentValue)
		if run.options.AstroDocument != nil {
			// A compiler failure leaves the document null, as astroDocument of engine-markup.ts.
			if document, err := run.options.AstroDocument(parsed.file, parsed.text); err == nil {
				encoded = document
			}
		}
		request.Documents = append(request.Documents, protocol.ParsedDocument{Kind: "astro", File: parsed.file, Document: encoded})
	}
	return request, nil
}
