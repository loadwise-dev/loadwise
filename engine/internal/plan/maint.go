package plan

import (
	"encoding/json"
	"math"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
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
	extension := strings.ToLower(nodeExtname(file))
	for _, language := range nonJsLanguages {
		if language[0] == extension {
			return true
		}
	}
	return false
}

// maintRun plans the maint child's scan request in the background.
type maintRun struct {
	root     string
	done     chan struct{}
	request  string
	notes    []string
	err      *Error
	listing  time.Duration
	polyglot time.Duration
	marshal  time.Duration
}

func startMaint(options Options, check *lwconfig.CheckOptions, root string, tree *files.WorkingTree, getenv func(string) string) *maintRun {
	run := &maintRun{root: root, done: make(chan struct{})}
	go func() {
		defer close(run.done)
		if err := run.plan(options, check, tree, getenv); err != nil {
			run.err = err
		}
	}()
	return run
}

// finish waits for the request and adds it to child.
func (run *maintRun) finish(child *Child, timings *PlanTimings) {
	<-run.done
	child.Notes = append(child.Notes, run.notes...)
	timings.Listing += run.listing
	timings.Polyglot += run.polyglot
	timings.Marshal += run.marshal
	if run.err != nil {
		child.Err = run.err
		return
	}
	child.Requests = append(child.Requests, []byte(run.request))
}

// plan is main, scanProject and scanSources of the maintainability CLI up to scanInGo's request.
func (run *maintRun) plan(options Options, check *lwconfig.CheckOptions, tree *files.WorkingTree, getenv func(string) string) *Error {
	root := run.root
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return &Error{Message: "Expected a project directory.", ExitCode: invalidInputCode}
	}
	ignore := lwconfig.IgnoredRules(check, "maint")
	var explicit *string
	if filename := check.Settings.Filename; filename != "" {
		explicit = &filename
	}
	settings, err := lwconfig.LoadWith(lwconfig.LoadOptions{Directory: root, Explicit: explicit, Ignore: ignore,
		Cwd: check.Cwd, Getenv: getenv})
	if err != nil {
		return asError(err)
	}
	run.notes = append(run.notes, settings.Notes...)
	parsed, err := lwconfig.PolicyFromConfig(settings.Maintainability)
	if err != nil {
		return asError(err)
	}
	workerLimit, failure := readWorkerLimit(getenv)
	if failure != nil {
		return failure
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
		return &Error{Message: err.Error(), ExitCode: invalidInputCode}
	}
	run.notes = append(run.notes, coverage.Notes...)
	jsFiles := []string{}
	otherSources := []string{}
	for _, file := range inventory {
		if isSourceInput(file) {
			jsFiles = append(jsFiles, file)
		} else if isOtherSource(file) {
			otherSources = append(otherSources, file)
		}
	}

	started = time.Now()
	polyglot := json.RawMessage(emptyPolyglot)
	if options.Polyglot != nil {
		if polyglot, err = options.Polyglot(root, otherSources); err != nil {
			return &Error{Message: err.Error(), ExitCode: 1}
		}
	}
	run.polyglot = time.Since(started)

	started = time.Now()
	defer func() { run.marshal = time.Since(started) }()
	policy, scanOptions, err := lwconfig.MaintPayload(lwconfig.MaintPayloadInput{
		Settings:        settings,
		Root:            root,
		JSFiles:         jsFiles,
		Ignored:         ignored.values,
		IgnoredSubtrees: ignoredSubtrees.values,
		Inventory:       inventory,
		InventorySkips:  len(coverage.SkippedFiles) > 0,
		Preview:         len(ignore) == 0,
	})
	if err != nil {
		return asError(err)
	}
	if len(jsFiles) < parallelMaintFromJSFiles {
		workerLimit = 1
	}
	w := &jsonWriter{}
	scanEnvelope(w, check.Cwd, options.PackageRoot, getenv, "maint", func() {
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
		w.key("polyglot")
		w.raw(string(polyglot))
		w.key("policy")
		w.raw(jskit.JSONStringify(policy))
		w.key("options")
		w.raw(jskit.JSONStringify(scanOptions))
		w.endObject()
	})
	w.endObject()
	run.request = w.String()
	return nil
}

func asError(err error) *Error {
	if checkErr, ok := err.(*lwconfig.Error); ok {
		return &Error{Message: checkErr.Message, ExitCode: checkErr.ExitCode()}
	}
	return &Error{Message: err.Error(), ExitCode: invalidInputCode}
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
	return max(1, min(int(limit), defaultMaintWorkerLimit, runtime.NumCPU()-1)), nil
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
