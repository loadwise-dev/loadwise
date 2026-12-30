package plan

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// nonJsLanguages is nonJsLanguages of polyglot/maintainability/rules.ts, in its key order.
var nonJsLanguages = [][2]string{
	{".py", "Python"}, {".go", "Go"}, {".java", "Java"}, {".cs", "C#"}, {".rs", "Rust"}, {".php", "PHP"},
	{".rb", "Ruby"}, {".kt", "Kotlin"}, {".kts", "Kotlin"}, {".c", "C"}, {".h", "C"}, {".cc", "C++"},
	{".cpp", "C++"}, {".cxx", "C++"}, {".hh", "C++"}, {".hpp", "C++"}, {".hxx", "C++"},
}

// emptyPolyglot is analyzePolyglot's result for no files.
const emptyPolyglot = `{"findings":[],"languageCounts":{},"unparsable":[]}`

func isOtherSource(file string) bool {
	extension := strings.ToLower(jskit.NodeExtname(file))
	for _, language := range nonJsLanguages {
		if language[0] == extension {
			return true
		}
	}
	return false
}

// maintRun plans the maint child's scan request in the background; with Options.Engine it also runs the scan there.
type maintRun struct {
	root     string
	done     chan struct{}
	request  *protocol.Request
	notes    []string
	err      *Error
	listing  time.Duration
	polyglot time.Duration
	marshal  time.Duration
	// unsupported is why Options.Engine cannot finish this child; it stops the plan before the engine request.
	unsupported string
	// changedLines is a --staged or --changed-since run; skipped one has no changed file to scan.
	changedLines, skipped bool
	// scan is the background scan Options.Engine runs; nil without an engine.
	scan *MaintScan
	// pending is the Polyglot call running beside the scan; nil when the request carries the analysis.
	pending *polyglotCall
}

func startMaint(options Options, check *lwconfig.CheckOptions, root string, tree *files.WorkingTree, getenv func(string) string) *maintRun {
	run := &maintRun{root: root, done: make(chan struct{})}
	if options.Engine != nil {
		run.scan = &MaintScan{done: make(chan struct{}), Root: root, tree: tree}
	}
	go func() {
		defer close(run.done)
		if run.scan != nil {
			defer close(run.scan.done)
		}
		defer func() {
			if recovered := recover(); recovered != nil {
				DebugDetails(getenv)
				run.fail(fmt.Sprint(recovered))
			}
		}()
		planned, err := run.plan(options, check, tree, getenv)
		if err != nil {
			run.err = err
		}
		if run.scan != nil {
			run.answer(options, planned)
		}
	}()
	return run
}

// fail ends the maintainability scan alone on a fault in Loadwise.
func (run *maintRun) fail(message string) {
	if run.scan != nil {
		run.scan.Failure, run.scan.Unsupported = message, message
		return
	}
	run.err = &Error{Message: message, ExitCode: invalidInputCode}
}

// finish waits for the request and adds it to child. With Options.Engine it hands child the background scan instead,
// so the scan keeps running beside the other children.
func (run *maintRun) finish(child *Child, timings *PlanTimings) {
	if run.scan != nil {
		run.scan.Directory = child.Argv[1]
		child.Maint = run.scan
		return
	}
	<-run.done
	child.Notes = append(child.Notes, run.notes...)
	timings.Listing += run.listing
	timings.Polyglot += run.polyglot
	timings.Marshal += run.marshal
	if run.err != nil || run.skipped {
		child.Err = run.err
		return
	}
	child.Requests = append(child.Requests, []byte(dumpScan(run.request)))
}

// maintPlanned is what scanInGo knows besides its request when the engine answers: the inputs of its PreviewScan.
type maintPlanned struct {
	settings         *lwconfig.Settings
	ignore           []string
	boundaries       []any
	inventory        []string
	workspaceFolders []string
	// reusable is scanInGo's reusable: a full listing with no workspace filter, exclude, ignore or unreadable entry.
	reusable bool
	// unreadable is a listing that left out folders it could not read.
	unreadable bool
	// links are the links the listing passed over, and filtered is one that the settings leave files out of.
	links    []string
	filtered bool
	// previewIdentifiers is the CLI's previewIdentifiers (no --ignore).
	previewIdentifiers bool
}

// plan is main, scanProject and scanSources of the maintainability CLI up to scanInGo's request.
func (run *maintRun) plan(options Options, check *lwconfig.CheckOptions, tree *files.WorkingTree, getenv func(string) string) (*maintPlanned, *Error) {
	root := run.root
	changedFiles := check.ChangedMaintFiles
	run.changedLines = changedFiles != nil
	if run.changedLines && len(changedFiles) == 0 {
		// The CLI reports before it reads the settings or lists the project.
		run.skipped = true
		return nil, nil
	}
	if info, err := observed.Stat(root); err != nil || !info.IsDir() {
		return nil, &Error{Message: "Expected a project directory.", ExitCode: invalidInputCode}
	}
	ignore := lwconfig.IgnoredRules(check, "maint")
	var explicit *string
	if filename := check.Settings.Filename; filename != "" {
		explicit = &filename
	}
	// Under `check` --config names the settings file; under `loadwise maint` it names a policy file.
	if check.Standalone != nil {
		explicit = check.Values.Config
	}
	settings, err := lwconfig.LoadWith(lwconfig.LoadOptions{Directory: root, Explicit: explicit, Ignore: ignore,
		Cwd: check.Cwd, Getenv: getenv})
	if err != nil {
		return nil, asError(err)
	}
	run.notes = append(run.notes, settings.Notes...)
	if check.Standalone != nil && check.Standalone.PolicyFile != "" {
		if settings.Maintainability, err = lwconfig.ReadPolicyFile(check.Standalone.PolicyFile); err != nil {
			return nil, asError(err)
		}
	}
	workspaceFolders, err := workspace.SelectedDirectoriesFrom(check.Cwd, root, check.Values.Workspace)
	if err != nil {
		return nil, asError(err)
	}
	parsed, err := lwconfig.PolicyFromConfig(settings.Maintainability)
	if err != nil {
		return nil, asError(err)
	}
	workerLimit, failure := readWorkerLimit(getenv)
	if failure != nil {
		return nil, failure
	}
	if options.Engine != nil && getenv(maintWorkersVariable) == "" {
		workerLimit = max(1, runtime.GOMAXPROCS(0))
	}

	started := time.Now()
	var ignored, ignoredSubtrees orderedSet
	var isIgnored func(string, bool) bool
	if settings.HasIgnore() {
		var mu sync.Mutex
		isIgnored = func(file string, subtree bool) bool {
			if !settings.IsIgnored(root, file, subtree) {
				return false
			}
			mu.Lock()
			if subtree {
				ignoredSubtrees.add(file)
			} else {
				ignored.add(file)
			}
			mu.Unlock()
			return true
		}
	}
	coverage := &files.Coverage{}
	inventory, err := files.List(root, files.Options{Exclude: parsed.Exclude, IsIgnored: isIgnored,
		Coverage: coverage, Shared: tree})
	run.listing = time.Since(started)
	if err != nil {
		return nil, &Error{Message: err.Error(), ExitCode: invalidInputCode}
	}
	// scanChangedFiles of scan-changed.ts: a change this large takes the full scan, which keeps every rule.
	if len(changedFiles) >= lwconfig.MaintainabilityParallelFrom {
		changedFiles = nil
	}
	if changedFiles != nil {
		keepFoldersOf(coverage, root, changedFiles)
	}
	if len(workspaceFolders) > 0 {
		keepFoldersOf(coverage, root, workspaceFolders)
	}
	run.notes = append(run.notes, coverage.Notes(check.Cwd)...)
	changed := map[string]bool{}
	for _, file := range changedFiles {
		changed[file] = true
	}
	analyze := options.Polyglot
	if changedFiles != nil && analyze != nil {
		analyze = withoutDuplicates(analyze)
	}
	jsFiles := []string{}
	otherSources := []string{}
	for _, file := range inventory {
		if changedFiles != nil && !changed[file] {
			continue
		}
		if isSourceInput(file) {
			jsFiles = append(jsFiles, file)
		} else if isOtherSource(file) {
			otherSources = append(otherSources, file)
		}
	}

	started = time.Now()
	headers := headerLanguages(root, otherSources)
	otherSources = slices.DeleteFunc(otherSources, func(file string) bool {
		language, other := headers[file]
		return other && language == unreadHeader
	})
	polyglot := json.RawMessage(emptyPolyglot)
	polyglotToken := ""
	if analyze != nil && (options.Engine == nil || len(otherSources) > 0) {
		limit, err := lwconfig.ParameterLimit(settings, root)
		if err != nil {
			return nil, asError(err)
		}
		request := PolyglotRequest{Root: root, Files: otherSources, HeaderLanguages: headers,
			ParameterLimit: limit,
			SkipHidden:     lwconfig.SkipsHiddenRules(check, getenv) && !check.Values.Watch}
		if options.Engine != nil && options.HoldPolyglot != nil {
			run.pending = startPolyglot(analyze, request)
			polyglotToken = nextPolyglotToken()
			options.HoldPolyglot(polyglotToken, run.pending.await)
		} else {
			result, err := analyze(request)
			if !run.takePolyglot(result, err) {
				return nil, run.err
			}
			polyglot = result.Analysis
		}
	} else if options.Engine != nil && len(otherSources) > 0 {
		// analyzePolyglot runs the ast-grep binary over these files (or notes that it is missing).
		run.unsupported = "maintainability checks of non-JavaScript sources (" + otherSources[0] + ")"
		return nil, nil
	}
	run.polyglot = time.Since(started)

	started = time.Now()
	defer func() { run.marshal = time.Since(started) }()
	// A requested fix indexes every identifier instead, as previewIdentifiers of the maint CLI says.
	previewIdentifiers := len(ignore) == 0 && check.FixSelection == nil
	policy, scanOptions, err := lwconfig.MaintPayload(lwconfig.MaintPayloadInput{
		Settings:         settings,
		Root:             root,
		JSFiles:          jsFiles,
		Ignored:          ignored.values,
		IgnoredSubtrees:  ignoredSubtrees.values,
		Inventory:        inventory,
		WorkspaceFolders: workspaceFolders,
		InventorySkips:   len(coverage.SkippedFiles) > 0,
		ChangedFiles:     changedFiles,
		Preview:          previewIdentifiers,
	})
	if err != nil {
		return nil, asError(err)
	}
	// A changed-lines scan of fewer files than that stays on one worker.
	if changedFiles != nil || len(jsFiles)+countPages(inventory) < parallelMaintFromJSFiles {
		workerLimit = 1
	}
	origin := scanOrigin{cwd: check.Cwd, packageRoot: options.PackageRoot, getenv: getenv}
	run.request = origin.request("maint", func(w *jsonWriter) {
		w.beginObject()
		w.key("root")
		w.str(root)
		w.key("inventory")
		w.strings(inventory)
		w.key("workerLimit")
		w.integer(workerLimit)
		w.key("inventorySkips")
		w.beginArray()
		for _, skipped := range coverage.SkippedFiles {
			w.beginObject()
			w.key("file")
			w.str(skipped.File)
			w.key("reason")
			w.str(skipped.Reason)
			w.endObject()
		}
		w.endArray()
		w.key("inventorySkippedLink")
		w.boolean(coverage.SkippedLink)
		w.key("languages")
		w.beginObject()
		for _, language := range nonJsLanguages {
			w.key(language[0])
			w.str(language[1])
		}
		w.endObject()
		if len(headers) > 0 {
			w.key("headerLanguages")
			w.beginObject()
			for _, file := range slices.Sorted(maps.Keys(headers)) {
				w.key(file)
				w.str(headers[file])
			}
			w.endObject()
		}
		if changedFiles != nil {
			w.key("changedFiles")
			w.strings(changedFiles)
		}
		w.key("polyglot")
		w.raw(string(polyglot))
		if polyglotToken != "" {
			w.key("polyglotToken")
			w.str(polyglotToken)
		}
		w.key("policy")
		w.raw(jskit.JSONStringify(policy))
		w.key("options")
		w.raw(jskit.JSONStringify(scanOptions))
		w.endObject()
	})

	return &maintPlanned{
		settings:           settings,
		ignore:             ignore,
		boundaries:         parsed.Boundaries,
		inventory:          inventory,
		workspaceFolders:   workspaceFolders,
		reusable:           changedFiles == nil && len(workspaceFolders) == 0 && len(parsed.Exclude) == 0 && !settings.HasIgnore() && len(coverage.SkippedFiles) == 0,
		unreadable:         len(coverage.SkippedFiles) > 0,
		links:              coverage.Links,
		filtered:           len(parsed.Exclude) > 0 || settings.HasIgnore(),
		previewIdentifiers: previewIdentifiers,
	}, nil
}

// keepFoldersOf keeps the unreadable folders that hold or lie in one of the root-relative paths a scan is limited to, its
// changed files or workspace folders: the scan reports nothing from the others.
func keepFoldersOf(coverage *files.Coverage, root string, scope []string) {
	coverage.SkippedFiles = slices.DeleteFunc(coverage.SkippedFiles, func(folder files.SkippedFile) bool {
		return !slices.ContainsFunc(scope, func(path string) bool {
			covered := filepath.Join(root, path)
			return system.IsPathInsideOrEqual(folder.File, covered) || system.IsPathInsideOrEqual(covered, folder.File)
		})
	})
}

// withoutDuplicates is analyzePolyglot with includeDuplicates false, as a changed-lines scan calls it: copies cannot be
// judged from the changed files alone.
func withoutDuplicates(analyze func(PolyglotRequest) (PolyglotResult, error)) func(PolyglotRequest) (PolyglotResult, error) {
	return func(request PolyglotRequest) (PolyglotResult, error) {
		result, err := analyze(request)
		if err != nil || result.Unsupported != "" {
			return result, err
		}
		var analysis map[string]json.RawMessage
		if err := json.Unmarshal(result.Analysis, &analysis); err != nil {
			return result, err
		}
		var findings []json.RawMessage
		if err := json.Unmarshal(analysis["findings"], &findings); err != nil {
			return result, err
		}
		kept := []json.RawMessage{}
		for _, raw := range findings {
			var finding struct{ RuleID string }
			if err := json.Unmarshal(raw, &finding); err != nil {
				return result, err
			}
			if finding.RuleID != "duplicate-implementation" {
				kept = append(kept, raw)
			}
		}
		if analysis["findings"], err = json.Marshal(kept); err != nil {
			return result, err
		}
		result.Analysis, err = json.Marshal(analysis)
		return result, err
	}
}

func asError(err error) *Error {
	if checkErr, ok := err.(*lwconfig.Error); ok {
		return &Error{Message: checkErr.Message, ExitCode: checkErr.ExitCode()}
	}
	return &Error{Message: err.Error(), ExitCode: invalidInputCode}
}

// countPages counts the HTML pages, whose script tags the scan reads to find entry points.
func countPages(inventory []string) int {
	pages := 0
	for _, file := range inventory {
		if strings.EqualFold(path.Ext(file), ".html") {
			pages++
		}
	}
	return pages
}

// readWorkerLimit is readWorkerLimit of maintainability/scan.ts.
func readWorkerLimit(getenv func(string) string) (int, *Error) {
	limit := float64(defaultMaintWorkerLimit)
	if configured := getenv(maintWorkersVariable); configured != "" {
		value, valid := jskit.ToNumber(configured)
		if !valid {
			value = math.NaN()
		}
		limit = value
	}
	if math.IsNaN(limit) || limit != math.Trunc(limit) || math.Abs(limit) > 1<<53-1 || limit < 1 {
		return 0, &Error{Message: maintWorkersVariable + " must be a positive integer.", ExitCode: invalidInputCode}
	}
	return max(1, min(int(limit), defaultMaintWorkerLimit, runtime.GOMAXPROCS(0)-1)), nil
}

type orderedSet struct {
	values []string
	seen   map[string]bool
}

func (set *orderedSet) add(value string) {
	if set.seen == nil {
		set.seen = map[string]bool{}
	}
	if !set.seen[value] {
		set.seen[value] = true
		set.values = append(set.values, value)
	}
}
