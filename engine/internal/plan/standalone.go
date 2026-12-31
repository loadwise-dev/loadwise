package plan

// The plan of a standalone checker (`loadwise perf`, `rel`, `maint`, `sec`, `a11y`): the one child process of
// `loadwise check` it is, run on the command line it was given.

import (
	"path/filepath"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// StandaloneSource is the command line of `loadwise perf`, `rel`, `sec` or `a11y`.
type StandaloneSource struct {
	// IsIgnored is whether the settings of the project folder ignore a file, for the notes discovery prints before Configure.
	IsIgnored func(file string) bool
	// Command is perf, rel, sec or a11y.
	Command string
	// Project is -p, "." without it.
	Project string
	// Named are the files named on the command line, of which Markup are those the markup scan reads.
	Named, Markup []string
	// Argv is the child's command line as check builds one, which the finish and the file scans read.
	Argv []string
	// Configure loads what depends on the folder discovery finds, such as its settings, into the CheckOptions.
	Configure func(source *workspace.Source) error
}

// BuildStandaloneSource plans and, with Options.Engine, scans one source checker. command is the whole command line,
// which --concurrency is read from.
func (options Options) BuildStandaloneSource(cwd string, command []string, check *lwconfig.CheckOptions,
	request StandaloneSource, getenv func(string) string) (*Plan, error) {
	cwd = filepath.Clean(cwd)
	concurrency, err := concurrencySetting(command, getenv)
	if err != nil {
		return nil, err
	}
	tree := options.workingTree()
	parses := tsconfig.NewSharedParses(cwd, tree.Directories(), options.FS)
	discovery := workspace.Options{
		Parses:      parses,
		Project:     request.Project,
		Workspaces:  check.Values.Workspace,
		Files:       request.Named,
		Policy:      check.Standalone.PolicyFile,
		Fix:         check.Standalone.Fix,
		Lister:      &lister{cwd: cwd, tree: tree, source: files.WorkspaceSource(check.Directory, tree)},
		Directories: tree.Directories(),
		IsChanged:   check.IsChangedFile,
		IsIgnored:   request.IsIgnored,
	}
	discovery.DeferPrograms = options.Engine != nil && !check.Standalone.ProgramsOnly
	if check.Values.Config != nil {
		discovery.Flags.LoadwiseConfig = *check.Values.Config
	}
	source, err := discoverStandalone(cwd, discovery, check, request)
	if err != nil {
		// What discovery noted before it failed prints ahead of its message.
		return &Plan{Notes: source.Notes}, &Error{Message: err.Error(), ExitCode: invalidInputCode}
	}
	if err := request.Configure(source); err != nil {
		return nil, err
	}
	plan := &Plan{Check: check, Directory: check.Directory}
	plan.CheckFolder = func(directory string) (workspace.CheckFolder, error) {
		return workspace.CheckFolderFacts(cwd, directory, discovery.Lister)
	}
	child := Child{Pillars: []string{request.Command}, Argv: request.Argv}
	run := &sourceRun{
		options:     options,
		check:       check,
		cwd:         cwd,
		getenv:      getenv,
		source:      source,
		concurrency: concurrency,
		resources:   options.machineResources().share(1),
		timings:     &plan.Timings,
		tree:        tree,
		parses:      parses,
	}
	run.plan(&child)
	plan.Children = []Child{child}
	return plan, nil
}

func discoverStandalone(cwd string, discovery workspace.Options, check *lwconfig.CheckOptions,
	request StandaloneSource) (*workspace.Source, error) {
	if check.Standalone.ProgramsOnly {
		return workspace.DiscoverWatched(cwd, discovery, request.Command)
	}
	return workspace.DiscoverStandalone(cwd, discovery, request.Command, request.Markup)
}

// programsOnly is true for a watch refresh, which reports the files its programs hold and scans the ignored ones too,
// dropping their findings from the report.
func (run *sourceRun) programsOnly() bool {
	return run.check.Standalone != nil && run.check.Standalone.ProgramsOnly
}

// BuildStandaloneMaint plans and scans `loadwise maint`: directory is its argument ("." without one) and root that
// folder.
func (options Options) BuildStandaloneMaint(check *lwconfig.CheckOptions, directory, root string,
	getenv func(string) string) *Plan {
	plan := &Plan{Check: check, Directory: check.Directory}
	tree := options.workingTree()
	run := startMaint(options, check, root, tree, getenv)
	child := Child{Pillars: []string{"maint"}, Argv: []string{"maint", directory}}
	run.finish(&child, &plan.Timings)
	plan.Children = []Child{child}
	return plan
}

// ReadyMaintScan is a scan that needs no engine run, such as the findings of a --graph file.
func ReadyMaintScan(scan MaintScan) *MaintScan {
	scan.done = make(chan struct{})
	close(scan.done)
	return &scan
}

// scansWholeProject is false for a scan the settings or a change narrow, or of files named on the command line.
func (run *sourceRun) scansWholeProject() bool {
	return run.onlyFiles == nil && len(run.source.NamedFiles) == 0
}

// scanNamedFiles is the `files.length` branch of scanSources: the named files are one program with the standalone
// defaults, and nothing else is swept.
func (run *sourceRun) scanNamedFiles() {
	named := make([]string, len(run.source.NamedFiles))
	for index, file := range run.source.NamedFiles {
		absolute := nodePath().Resolve(run.cwd, file)
		if !run.fileExists(absolute) || !isSourceInput(file) {
			throw(sourceFileError(file, absolute))
		}
		named[index] = absolute
	}
	run.scan(named, run.standaloneOptions(), func(string) bool { return true }, "")
	run.runPending()
	if run.options.Engine != nil {
		run.printCarrierNotes()
		run.finishScan()
	}
}

// sourceFileError is sourceFileInputError of source-inputs.ts.
func sourceFileError(file, absolute string) string {
	if info, err := observed.Stat(absolute); err == nil && info.IsDir() {
		return file + " is a directory; pass it with -p " + file + " to scan a project."
	}
	return SourceFileErrorPrefix + file
}

// SourceFileErrorPrefix starts the failure of a named file that is no source file.
const SourceFileErrorPrefix = "Expected an existing JS or TS source file: "

// writeSnapshot adds the --schema snapshot of a standalone checker to a program request.
func writeSnapshot(w *jsonWriter, check *lwconfig.CheckOptions) {
	if standalone := check.Standalone; standalone != nil && standalone.Snapshot != nil {
		w.key("snapshot")
		w.raw(string(standalone.Snapshot))
	}
}

// FolderBoundaries are the policy.boundaries of a parsed maintainability policy.
func FolderBoundaries(boundaries []any) []model.FolderBoundary { return folderBoundaries(boundaries) }
