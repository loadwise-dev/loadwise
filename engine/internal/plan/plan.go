package plan

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/rootowners"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
)

// Plan is what `loadwise check` sends the engine before it has any engine answer.
type Plan struct {
	// Children are the checker processes check starts, in the order it starts them.
	Children []Child
	// Notes are the stderr lines check itself prints before its children report.
	Notes   []string
	Timings PlanTimings
}

// Child is one checker process of check and the engine requests it sends first.
type Child struct {
	// Argv follows `loadwise`.
	Argv []string
	// Requests are the JSON texts the child writes to the engine, in order: for the source child its markup scan and
	// its first program request, for maint its scan. Other children are not planned and have none.
	Requests []json.RawMessage
	// Notes are the stderr lines the child prints before and between these requests.
	Notes []string
	// Err is the failure that ends the child before it sends another request; nil when it gets that far.
	Err *Error
}

// Error is a failure Node reports with a message and an exit code.
type Error struct {
	Message  string
	ExitCode int
}

func (e *Error) Error() string { return e.Message }

// invalidInputCode is the exit code of a check or checker that cannot run: invalid flags, config or project.
const invalidInputCode = lwconfig.InvalidInputCode

// AnalyzesRoot is the result of entryRootOwners of lib/performance/analysis/root-owners.ts: whether the config's
// program reports a root file several entries list, or leaves it to another config.
type AnalyzesRoot = rootowners.AnalyzesRoot

// RootOwners builds AnalyzesRoot for the scan entries, with each config's parse and the text reader of the scan
// (component scripts first, then the disk). rootowners.New is the default.
type RootOwners func(entries []workspace.ScanEntry, parse func(config string) (*tsconfig.Parsed, error), read func(file string) (string, bool)) AnalyzesRoot

// Options are the parts of a plan this package does not compute itself.
type Options struct {
	// PackageRoot is the folder of the installed Loadwise package that Node sends as packageRoot.
	PackageRoot string
	// Polyglot is analyzePolyglot of lib/maintainability/polyglot.ts for the maint request's non-JavaScript sources,
	// as the JSON Node sends. Nil sends an empty analysis.
	Polyglot func(root string, files []string) (json.RawMessage, error)
	// AstroDocument is astroDocument of lib/accessibility/astro-document.ts: the parsed document of an Astro
	// component's source, as JSON. Nil sends null, as Node does for a component the compiler cannot parse.
	AstroDocument func(file, source string) (json.RawMessage, error)
	// RootOwners is the root ownership of the scan entries; nil is rootowners.New.
	RootOwners RootOwners
	// Resources overrides the cores and free memory of the machine.
	Resources *Resources
}

// Build plans `loadwise <argv>` run in cwd with the environment env (nil reads the process environment), with the
// default Options. LOADWISE_ENGINE is always "go".
func Build(cwd string, argv []string, env func(string) string) (*Plan, error) {
	return Options{}.Build(cwd, argv, env)
}

// Build plans `loadwise <argv>` run in cwd. The error is a check that ends before it starts a checker, with the
// message and exit code Node prints.
func (options Options) Build(cwd string, argv []string, env func(string) string) (*Plan, error) {
	started := time.Now()
	getenv := func(name string) string {
		if name == "LOADWISE_ENGINE" {
			return "go"
		}
		if env == nil {
			return os.Getenv(name)
		}
		return env(name)
	}
	cwd = filepath.Clean(cwd)
	plan := &Plan{}
	timings := &plan.Timings
	phase := time.Now()
	check, err := lwconfig.ParseCommandLine(argv, cwd, getenv)
	timings.Config = time.Since(phase)
	if err != nil {
		return nil, checkError(err)
	}
	if err := supported(check); err != nil {
		return nil, err
	}
	concurrency, err := concurrencySetting(argv, getenv)
	if err != nil {
		return nil, err
	}
	plan.Notes = append(plan.Notes, check.Notes...)
	tree := files.NewWorkingTree()

	var maint *maintRun
	if slices.Contains(check.Selected, "maint") {
		maint = startMaint(options, check, check.Directory, tree, getenv)
	}

	lister := &lister{tree: tree, source: files.WorkspaceSource(check.Directory, tree)}
	phase = time.Now()
	target, err := workspace.Discover(cwd, discoveryOptions(check, lister, getenv))
	timings.Discovery = time.Since(phase) - lister.elapsed
	timings.Listing += lister.elapsed
	if err != nil {
		return nil, &Error{Message: err.Error(), ExitCode: invalidInputCode}
	}
	plan.Notes = append(plan.Notes, target.Notes...)
	if source := target.Source; source != nil && len(source.Commands) == 1 && source.Commands[0] == "a11y" {
		// Its markup request covers every template in "a11y" mode, which discovery does not list.
		return nil, &UnsupportedError{Reason: "the accessibility checker run alone"}
	}

	resources := options.machineResources()
	for _, child := range target.Children {
		if len(child.Argv) == 0 {
			continue
		}
		planned := Child{Argv: child.Argv}
		switch {
		case child.Argv[0] == "maint" && maint != nil:
			root := resolvePath(cwd, child.Argv[1])
			if root != maint.root {
				maint = startMaint(options, check, root, tree, getenv)
			}
			maint.finish(&planned, timings)
		case target.Source != nil && isSourceChild(child, target.Source):
			source := &sourceRun{
				options:     options,
				check:       check,
				cwd:         cwd,
				getenv:      getenv,
				source:      target.Source,
				concurrency: concurrency,
				resources:   resources.share(programBuilders(check.Selected, target.Source)),
				timings:     timings,
			}
			source.plan(&planned)
		}
		plan.Children = append(plan.Children, planned)
	}
	timings.Total = time.Since(started)
	return plan, nil
}

// isSourceChild reports whether child is the checker Discover replayed: its command and --with list are the
// source's commands.
func isSourceChild(child workspace.Child, source *workspace.Source) bool {
	return len(source.Commands) > 0 && child.Argv[0] == source.Commands[0] && len(child.Argv) > 1 && child.Argv[1] == "-p"
}

// programBuilders is the share pillars.ts divides the machine by: one shared child builds the programs of every
// source checker in it, and any other source checker builds its own, even one skipped for want of sources.
func programBuilders(selected []string, source *workspace.Source) int {
	sources := 0
	for _, name := range selected {
		if name != "maint" {
			sources++
		}
	}
	if shared := len(source.Commands); shared >= 2 {
		return 1 + sources - shared
	}
	return sources
}

func checkError(err error) error {
	var checkErr *lwconfig.Error
	if errors.As(err, &checkErr) {
		return &Error{Message: checkErr.Message, ExitCode: checkErr.ExitCode()}
	}
	return &Error{Message: err.Error(), ExitCode: invalidInputCode}
}

// errUnsupported marks a check whose requests depend on Git history or named files, which this plan leaves out.
var errUnsupported = errors.New("plan: unsupported check")

// UnsupportedError is a check the plan does not cover.
type UnsupportedError struct{ Reason string }

func (e *UnsupportedError) Error() string { return "plan: " + e.Reason + " is not planned" }

func (e *UnsupportedError) Unwrap() error { return errUnsupported }

func supported(check *lwconfig.CheckOptions) error {
	values := check.Values
	switch {
	case values.Staged || values.Uncommitted || values.ChangedSince != nil:
		return &UnsupportedError{Reason: "a changed-lines check"}
	case values.Watch:
		return &UnsupportedError{Reason: "--watch"}
	case check.Baseline.WriteBaseline != nil:
		return &UnsupportedError{Reason: "--write-baseline"}
	case len(values.Workspace) > 0 && slices.Contains(check.Selected, "maint"):
		return &UnsupportedError{Reason: "maint with --workspace"}
	}
	return nil
}

func resolvePath(base, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(base, path)
}
