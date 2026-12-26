package plan

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
)

// programRequest is runPlannedPrograms and engineRequest of go-engine.ts for the jobs of one runPending. It returns
// the jobs the request holds: the parts of a split program take its place, in order.
func (run *sourceRun) programRequest(jobs []*programJob) (string, []*programJob) {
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
	w := &jsonWriter{}
	w.Grow(estimatedSize(jobs))
	w.beginObject()
	w.key("version")
	w.integer(engineProtocolVersion)
	w.key("concurrency")
	w.integer(max(1, workers))
	w.key("omitInputs")
	w.boolean(true)
	w.key("currentDirectory")
	w.str(run.cwd)
	w.key("pillars")
	w.strings(run.pillars)
	w.key("policy")
	w.raw(jskit.JSONStringify(policy))
	w.key("reviewFixes")
	// `loadwise sec` alone never asks for the fixes that need review.
	fix := run.check.Standalone != nil && run.check.Standalone.Fix
	w.boolean((run.check.Format != "text" || fix) && !run.securityAlone())
	w.key("separatesAnalyzerSkips")
	w.boolean(run.sharedPillars)
	writeSnapshot(w, run.check)
	w.key("sqlParser")
	w.boolean(true)
	w.key("packageRoot")
	w.str(run.options.PackageRoot)
	writeOnlyFilter(w, run.getenv)
	if rules := lwconfig.SkipRules(run.check.Settings, run.check, run.getenv); len(rules) > 0 {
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
	return w.String(), jobs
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

// writeOnlyFilter is onlyFilter of go-engine.ts: the porting units and rules the parity harness limits the engine to.
func writeOnlyFilter(w *jsonWriter, getenv func(string) string) {
	units, rules := listed(getenv(onlyEngineUnitsVariable)), listed(getenv(onlyEngineRulesVariable))
	if len(units) == 0 && len(rules) == 0 {
		return
	}
	w.key("only")
	w.beginObject()
	w.key("units")
	w.strings(units)
	w.key("rules")
	w.strings(rules)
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
	packageRoot string
	getenv      func(string) string
}

// scanEnvelope writes the request of runScanKind around a scan's payload.
func scanEnvelope(w *jsonWriter, origin scanOrigin, kind string, payload func()) {
	w.beginObject()
	w.key("version")
	w.integer(engineProtocolVersion)
	w.key("currentDirectory")
	w.str(origin.cwd)
	w.key("pillars")
	w.strings(nil)
	w.key("omitInputs")
	w.boolean(true)
	w.key("packageRoot")
	w.str(origin.packageRoot)
	writeOnlyFilter(w, origin.getenv)
	w.key("jobs")
	w.strings(nil)
	w.key("scans")
	w.beginArray()
	w.beginObject()
	w.key("kind")
	w.str(kind)
	w.key("payload")
	payload()
	w.endObject()
	w.endArray()
}

// markupRequest is scanMarkupInGo of engine-markup.ts for markup files discovery planned.
func (run *sourceRun) markupRequest(markup *workspace.MarkupPayload) (string, error) {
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
	w := &jsonWriter{}
	origin := scanOrigin{cwd: run.cwd, packageRoot: run.options.PackageRoot, getenv: run.getenv}
	scanEnvelope(w, origin, "markup", func() {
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
	w.key("documents")
	w.beginArray()
	for _, parsed := range documents {
		encoded := json.RawMessage(defaultAstroDocumentValue)
		if run.options.AstroDocument != nil {
			// A compiler failure leaves the document null, as astroDocument of engine-markup.ts.
			if document, err := run.options.AstroDocument(parsed.file, parsed.text); err == nil {
				encoded = document
			}
		}
		w.beginObject()
		w.key("kind")
		w.str("astro")
		w.key("file")
		w.str(parsed.file)
		w.key("document")
		w.raw(string(encoded))
		w.endObject()
	}
	w.endArray()
	w.endObject()
	return w.String(), nil
}
