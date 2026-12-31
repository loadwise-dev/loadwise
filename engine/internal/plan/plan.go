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
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// Plan is what `loadwise check` sends the engine before it has any engine answer.
type Plan struct {
	// Children are the checker processes check starts, in the order it starts them.
	Children []Child
	// Notes are the stderr lines check itself prints before its children report.
	Notes   []string
	Timings PlanTimings
	// Check is the parsed `loadwise check` command line and settings.
	Check *lwconfig.CheckOptions
	// Directory is the folder check runs for (Target.Directory).
	Directory string
	// ChangedLines holds pre-read git changes for `--staged`, `--uncommitted`, or `--changed-since`, when active.
	ChangedLines *ChangedScope
	// CheckFolder answers what check asks about a folder once its scan found automatic fixes, with the plan's file
	// listing.
	CheckFolder func(directory string) (workspace.CheckFolder, error)
}

// Child is one checker process of check and the engine requests it sends first.
type Child struct {
	// Pillars are the checkers whose reports the child prints, in report order.
	Pillars []string
	// NotApplicable is the reason a checker was skipped, such as "no-frontend-sources"; Argv is then empty.
	NotApplicable string
	// Argv follows `loadwise`.
	Argv []string
	// Requests are the JSON texts the child writes to the engine, in order: for the source child its markup scan and
	// its first program request, for maint its scan. Other children are not planned and have none.
	Requests []json.RawMessage
	// Notes are the stderr lines the child prints before and between these requests.
	Notes []string
	// Err is the failure that ends the child before it sends another request; nil when it gets that far.
	Err *Error
	// Source is the finished scan of the source child, set when Options.Engine ran it (source_scan.go).
	Source *SourceScan
	// Maint is the finished scan of the maint child, set when Options.Engine ran it (maint_scan.go).
	Maint *MaintScan
}

// Error is a failure the check reports with a message and an exit code.
type Error struct {
	Message  string
	ExitCode int
	// Printed is all that goes to stderr for the failure when that is more than Message: a command line error it does not
	// expect also gets the crash-report hint.
	Printed string
	// Crash is set for an unexpected failure the launcher is to report.
	Crash bool
}

// Stderr is what the check prints for the failure.
func (e *Error) Stderr() string {
	if e.Printed != "" {
		return e.Printed
	}
	return e.Message + "\n"
}

func (e *Error) Error() string { return e.Message }

// invalidInputCode is the exit code of a check or checker that cannot run: invalid flags, config or project.
const invalidInputCode = lwconfig.InvalidInputCode

// AnalyzesRoot tells whether the config's program reports a root file several entries list, or leaves it to another
// config.
type AnalyzesRoot = rootowners.AnalyzesRoot

// RootOwners builds AnalyzesRoot for the scan entries, with each config's parse and the text reader of the scan
// (component scripts first, then the disk). rootowners.New is the default.
type RootOwners func(entries []workspace.ScanEntry, parse func(config string) (*tsconfig.Parsed, error), read func(file string) (string, bool)) AnalyzesRoot

// PolyglotRequest is what analyzePolyglot reads: the project, its non-JavaScript sources (project-relative, forward
// slashes) and the long-parameter-list limit of each.
type PolyglotRequest struct {
	Root  string
	Files []string
	// HeaderLanguages names the language of each `.h` file among Files that is not C.
	HeaderLanguages map[string]string
	ParameterLimit  func(file string) float64
	// SkipHidden leaves unscanned what could only give findings the report hides.
	SkipHidden bool
}

// PolyglotResult is the analysis JSON with the notes the scan writes to stderr, or the reason the JavaScript must run
// the scan instead.
type PolyglotResult struct {
	Analysis    json.RawMessage
	Notes       []string
	Unsupported string
}

// Options are the parts of a plan this package does not compute itself.
type Options struct {
	// PackageRoot is the folder of the installed Loadwise package, sent to the engine as packageRoot.
	PackageRoot string
	// Polyglot is the maintainability analysis of the maint request's non-JavaScript sources, as the JSON the request
	// carries. Nil sends an empty analysis, unless Engine is set and there are such sources.
	Polyglot func(request PolyglotRequest) (PolyglotResult, error)
	// HoldPolyglot, when set with Engine, lets the maint scan run beside Polyglot, which then runs on its own
	// goroutine: the engine request names token instead of carrying the analysis, and await blocks until it is done,
	// returning false when it failed.
	HoldPolyglot func(token string, await func() (json.RawMessage, bool))
	// AstroDocument is the parsed document of an Astro component's source, as JSON. Nil sends null, which stands for a
	// component the compiler cannot parse.
	// component the compiler cannot parse.
	AstroDocument func(file, source string) (json.RawMessage, error)
	// RootOwners is the root ownership of the scan entries; nil is rootowners.New.
	RootOwners RootOwners
	// Resources overrides the cores and free memory of the machine.
	Resources *Resources
	// Engine runs the children's engine requests in this process. When set, Build runs every child to its end instead
	// of stopping at its first request, and leaves the finished scans on Child.Source and Child.Maint.
	Engine Engine
	// FS, when set, is shared with the engine session so planning and scanning read each file from disk at most once.
	FS vfs.FS
	// ShareDirectories, when set, receives the folders the plan reads, for the engine to list them without the disk.
	ShareDirectories func(directories *files.Directories)
	// Admit, when set, refuses a parsed check before any scan starts.
	Admit func(check *lwconfig.CheckOptions) error
	// StartSchemaScan, when set, starts the schema file checks of a source child with the argv it runs, beside its
	// program scans; the scan keeps the result on SourceScan.SchemaFindings.
	StartSchemaScan func(argv []string, source *workspace.Source) SchemaFindings
	// StartMaint, when set, receives a maint child as soon as its background scan is planned, before the other
	// children run; Child.Maint is set.
	StartMaint func(child Child)
}

// workingTree is the check's own tree, whose folders the engine may list without reading them again.
func (options Options) workingTree() *files.WorkingTree {
	tree := files.NewWorkingTree()
	if options.ShareDirectories != nil {
		options.ShareDirectories(tree.Directories())
	}
	return tree
}

// SchemaFindings waits for the schema file checks a source child started.
type SchemaFindings func() ([]*rule.Finding, []model.SkippedFile, error)

// Build plans `loadwise <argv>` run in cwd with the environment env (nil reads the process environment), with the
// default Options.
func Build(cwd string, argv []string, env func(string) string) (*Plan, error) {
	return Options{}.Build(cwd, argv, env)
}

// Build plans `loadwise <argv>` run in cwd. The error is a check that ends before it starts a checker, with the
// message and exit code to print.
func (options Options) Build(cwd string, argv []string, env func(string) string) (*Plan, error) {
	started := time.Now()
	getenv := env
	if getenv == nil {
		getenv = os.Getenv
	}
	cwd = filepath.Clean(cwd)
	plan := &Plan{}
	timings := &plan.Timings
	defer func() { timings.Total = time.Since(started) }()
	phase := time.Now()
	check, err := lwconfig.ParseCommandLine(argv, cwd, getenv)
	timings.Config = time.Since(phase)
	if err != nil {
		return nil, checkError(err)
	}
	if err := supported(check); err != nil {
		return nil, err
	}
	// A bad selector invalidates the whole request, before concurrent checkers start.
	if len(check.Values.Workspace) != 0 {
		if _, err := workspace.SelectedDirectoriesFrom(cwd, check.Directory, check.Values.Workspace); err != nil {
			return nil, checkError(&lwconfig.Error{Message: err.Error(), Usage: true})
		}
	}
	if options.Admit != nil {
		if err := options.Admit(check); err != nil {
			return nil, err
		}
	}
	concurrency, err := concurrencySetting(argv, getenv)
	if err != nil {
		return nil, err
	}
	plan.Notes = append(plan.Notes, check.Notes...)
	plan.Check = check
	plan.Directory = check.Directory
	if changed, done, err := prepareChangedLines(check, options.Engine != nil); err != nil {
		return nil, err
	} else if changed != nil {
		plan.ChangedLines = changed
		plan.Notes = append(plan.Notes, changed.Notices...)
		if done {
			timings.Total = time.Since(started)
			return plan, nil
		}
	}
	tree := options.workingTree()

	var maint *maintRun
	runMaint := slices.Contains(check.Selected, "maint") && !plan.ChangedLines.skipsMaint()
	// Discover emits one maint child. Its root is "." when the absolute
	// project equals cwd, even with --workspace (selectors follow the root).
	// For other paths let discovery resolve any links before starting work.
	if runMaint && filepath.IsAbs(cwd) && check.Directory == cwd {
		maint = startMaint(options, check, check.Directory, tree, getenv)
	}

	parses := tsconfig.NewSharedParses(cwd, tree.Directories(), options.FS)
	startPackages := options.startEarlyConfigs(check, parses)
	lister := &lister{cwd: cwd, tree: tree, source: files.WorkspaceSource(check.Directory, tree)}
	if options.Engine != nil && slices.ContainsFunc(check.Selected, func(name string) bool { return name != "maint" }) {
		// Every listing of the discovery starts from the repository's; the discovery reads the packages meanwhile.
		go lister.prepare(check.Directory)
	}
	phase = time.Now()
	discovery := discoveryOptions(check, lister, getenv)
	discovery.DeferPrograms = options.Engine != nil
	discovery.Directories = tree.Directories()
	discovery.OnPackages = startPackages
	discovery.Parses = parses
	discovery.IsChanged = check.IsChangedFile
	discovery.HasInfrastructureFiles = infrastructureProbe(options.FS, cwd)
	target, err := workspace.Discover(cwd, discovery)
	timings.Discovery = time.Since(phase) - lister.elapsed
	timings.Listing += lister.elapsed
	if err != nil {
		return nil, &Error{Message: err.Error(), ExitCode: invalidInputCode}
	}
	plan.Notes = append(plan.Notes, target.Notes...)
	plan.Directory = target.Directory
	plan.CheckFolder = func(directory string) (workspace.CheckFolder, error) {
		return workspace.CheckFolderFacts(cwd, directory, lister)
	}
	resources := options.machineResources()
	isMaint := func(child workspace.Child) bool {
		return runMaint && len(child.Argv) > 0 && child.Argv[0] == "maint"
	}
	planMaint := func(child workspace.Child) Child {
		planned := Child{Pillars: child.Pillars, NotApplicable: child.NotApplicable, Argv: child.Argv}
		run := maint
		if run == nil {
			run = startMaint(options, check, resolvePath(cwd, child.Argv[1]), tree, getenv)
		}
		run.finish(&planned, timings)
		if options.StartMaint != nil && planned.Maint != nil {
			options.StartMaint(planned)
		}
		return planned
	}
	// With an engine the maint children take their background scans first, so StartMaint finishes them beside the
	// source child's programs.
	early := map[int]Child{}
	if options.Engine != nil {
		for index, child := range target.Children {
			if isMaint(child) {
				early[index] = planMaint(child)
			}
		}
	}
	for index, child := range target.Children {
		if len(child.Argv) == 0 {
			if options.Engine != nil {
				plan.Children = append(plan.Children, Child{Pillars: child.Pillars, NotApplicable: child.NotApplicable})
			}
			continue
		}
		planned, started := early[index]
		if !started {
			planned = Child{Pillars: child.Pillars, NotApplicable: child.NotApplicable, Argv: child.Argv}
		}
		childSource, sourceError := target.Source, target.SourceError
		// A second source child, the accessibility checker beside perf's markup check, has a discovery of its own.
		if isSecondSourceChild(child, target.Source) {
			own := discovery
			own.Project = child.Argv[2]
			childSource, err = workspace.DiscoverSource(cwd, own, []string{child.Argv[0]})
			sourceError = ""
			if err != nil {
				sourceError = err.Error()
			}
		}
		switch {
		case started:
		case isMaint(child):
			planned = planMaint(child)
		case childSource != nil && isSourceChild(child, childSource) && plan.ChangedLines.skipsSource(check, childSource.Commands):
			planned.Source = &SourceScan{Source: childSource, Settings: check.Settings}
		case childSource != nil && isSourceChild(child, childSource):
			if sourceError != "" {
				planned.Notes = slices.Clone(childSource.Notes)
				planned.Err = &Error{Message: sourceError, ExitCode: invalidInputCode}
				break
			}
			childCheck, settingsNotes, err := sourceCheck(check, childSource.Directory, getenv)
			if err != nil {
				planned.Notes = slices.Clone(childSource.Notes)
				planned.Err = &Error{Message: err.Error(), ExitCode: invalidInputCode}
				break
			}
			planned.Notes = settingsNotes
			source := &sourceRun{
				options:     options,
				check:       childCheck,
				cwd:         cwd,
				getenv:      getenv,
				source:      childSource,
				concurrency: concurrency,
				resources:   resources.share(programBuilders(check.Selected, childSource)),
				timings:     timings,
				tree:        tree,
				parses:      parses,
			}
			source.plan(&planned)
		}
		plan.Children = append(plan.Children, planned)
	}
	timings.Total = time.Since(started)
	return plan, nil
}

// isSecondSourceChild reports whether child scans sources but is not the checker Discover replayed.
func isSecondSourceChild(child workspace.Child, replayed *workspace.Source) bool {
	return len(child.Argv) > 2 && child.Argv[1] == "-p" && (replayed == nil || !isSourceChild(child, replayed))
}

// sourceCheck is check as the source child sees it: it loads the settings of the folder it scans, which differ from
// the checked folder's when a config above that folder covers it. It returns the notes loading them printed.
func sourceCheck(check *lwconfig.CheckOptions, directory string, getenv func(string) string) (*lwconfig.CheckOptions, []string, error) {
	directory = resolvePath(check.Cwd, directory)
	if check.Values.Config != nil || system.FileKey(directory) == system.FileKey(check.Directory) {
		return check, nil, nil
	}
	settings, err := lwconfig.LoadSourceSettings(directory, nil, check.Values.Ignore, getenv)
	if err != nil {
		return nil, nil, err
	}
	child := *check
	child.Settings = settings
	return &child, settings.Notes, nil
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
		return &Error{Message: checkErr.Message, ExitCode: checkErr.ExitCode(), Printed: checkErr.Stderr()}
	}
	return &Error{Message: err.Error(), ExitCode: invalidInputCode}
}

// supported refuses a watch: the loadwise command watches, and runs the engine once for each change.
func supported(check *lwconfig.CheckOptions) error {
	if check.Values.Watch {
		return &Error{Message: "--watch is run by the loadwise command, not by its scan engine.", ExitCode: invalidInputCode}
	}
	return nil
}

func resolvePath(base, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(base, path)
}
