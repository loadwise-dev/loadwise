// Package workspace plans what `loadwise check` scans without running a checker: the children the parent starts,
// and for the shared source child its monorepo packages, scan entries, program jobs and markup files.
//
// It covers workspace discovery and selection, the choice between a monorepo and a single project, the scan entries
// and their visit order, the frontend and markup files, and which checker children run with which flags. Paths keep
// Node's native spelling, with backslashes on Windows.
package workspace

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"

	planfiles "github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
)

// SkippedFile is a file or folder the inventory could not list.
type SkippedFile struct {
	File   string
	Reason string
}

// ListRequest asks for the files under Dir, as lib/shared/system/project-files.ts listFiles does.
type ListRequest struct {
	// Dir is an absolute native path.
	Dir string
	// Exclude are sub-folders of Dir, as relative POSIX paths, whose files are left out.
	Exclude []string
	// IsIgnored, when set, leaves out a relative POSIX path; subtree is true for a folder.
	IsIgnored func(relative string, subtree bool) bool
	// CollectSkipped asks for the unreadable entries in Listing.SkippedFiles, as the frontend inventory's coverage
	// option does; otherwise they are only noted.
	CollectSkipped bool
}

// Listing is the result of a ListRequest. Files are relative POSIX paths in listFiles order.
type Listing struct {
	Files        []string
	SkippedFiles []SkippedFile
	// Notes are the lines listFiles prints for the folders SkippedFiles names.
	Notes []string
}

// Lister lists project files with the Git-aware rules of listFiles; it may share one Git listing across requests.
type Lister interface {
	List(request ListRequest) (Listing, error)
}

// Prober is a Lister that can tell which notes a presence probe prints, which stops at its first match.
type Prober interface {
	ProbeNotes(request ListRequest, matches func(file string) bool) []string
}

// Options are the `loadwise check` selections Discover plans for.
type Options struct {
	// Project is the checked folder, relative to the working directory or absolute; "" is ".".
	Project    string
	Workspaces []string
	// Files are the source files named on the command line.
	Files []string
	// Checkers are the selected checkers (perf, rel, maint, sec, a11y); nil selects all of them.
	Checkers []string
	Flags    CheckFlags
	Fix      bool
	Policy   string
	Lister   Lister
	// IsScanned is the settings' ignore filter for a markup file; nil scans every file.
	IsScanned func(absolute string) bool
	// IsIgnored is whether the settings ignore a source file a note would name; nil when IsScanned tells.
	IsIgnored func(absolute string) bool
	// IsChanged is whether a changed-lines check reads the file at a real path; nil for a check of every file.
	IsChanged func(realPath string) bool
	// HasInfrastructureFiles reports whether security has infrastructure files to check; nil means none.
	HasInfrastructureFiles func(directory string) bool
	// Directories are the check's shared directory reads; nil reads each directory itself.
	Directories *planfiles.Directories
	// DeferPrograms keeps only the config-to-package mapping for callers that
	// will plan their own files and requests. References are still validated.
	DeferPrograms bool
	// Parses are the check's parsed configs, which its scan shares; nil parses them for this discovery alone.
	Parses *tsconfig.SharedParses
	// OnPackages, when set, receives the configs of the packages as soon as Discover knows them.
	OnPackages func(configs []string)
}

// Source is the discovery of the source child (`perf -p <dir> --with ...`): what its program and markup requests
// cover.
type Source struct {
	// Commands are the child's checker followed by its --with checkers.
	Commands []string
	// Project is the child's -p argument.
	Project   string
	Workspace *Workspace
	// Directory names the project in ids and holds its settings.
	Directory string
	// InferredFiles are the sources of a package without a config; nil when it has a config.
	InferredFiles []string
	SkipProgram   bool
	// ScriptsLeftOut is true when no config was found and JavaScript or TypeScript files were left unchecked.
	ScriptsLeftOut bool
	// ComponentsLeftOut is true when JSX files were left out beside inferred packages or projects, or React scripts in
	// a folder without a manifest: the scripts sure to matter to accessibility.
	ComponentsLeftOut bool
	// FilesOnly is true for `loadwise sec` alone on a folder without a project config, whose project-file counts
	// join its report.
	FilesOnly bool
	Entries   []ScanEntry
	// StandaloneFiles are checked with the standalone defaults; StandaloneScope is nil when unset.
	StandaloneFiles    []string
	StandaloneScope    []string
	StandaloneExcluded []string
	// WorkspaceBoundaries maps declared member folders to true and negated folders to false.
	WorkspaceBoundaries map[string]bool
	// NamedFiles are the source files named on the command line, which a standalone checker scans instead of a
	// project.
	NamedFiles []string
	Programs   []Program
	// Markup is the payload of the child's first markup request; nil when it sends none.
	Markup *MarkupPayload
	// AccessibilityMarkup is the payload of the a11y markup scan the child's accessibility report runs; nil when it
	// sends none.
	AccessibilityMarkup *MarkupPayload
	Notes               []string
}

// Target is what `loadwise check` runs for a folder.
type Target struct {
	Directory string
	Children  []Child
	// Notes are the parent's stderr notes in order.
	Notes  []string
	Source *Source
	// SourceError is what ended the replay of the source child, which fails that child alone.
	SourceError string
}

type frontendListing struct {
	listing Listing
	err     string
	// noted are the note lists that already have the listing's lines: each stands for one Node process.
	noted map[*[]string]bool
}

type planner struct {
	cwd              string
	options          Options
	fs               *files
	configs          *configReader
	lister           Lister
	listings         map[string][]string
	frontendListings map[string]frontendListing
	boundaries       map[string]func(string) bool
	discovered       map[string]workspaceList
	packagesByRoot   map[string][][2]string
	probed           map[string]bool
	rootByDirectory  map[string]string
	// unreadableManifests are the folders whose manifest noteUnreadableManifest has noted.
	unreadableManifests map[string]bool
	notes               *[]string

	workspaceBoundaries map[string]bool
	// probedScripts are the plain scripts read for JSX or React code, and whether they hold any.
	probedScripts map[string]bool
}

func newPlanner(cwd string, options Options) *planner {
	return &planner{
		cwd:              filepath.Clean(cwd),
		options:          options,
		fs:               newFiles(options.Directories),
		configs:          newConfigReader(cwd, options.Directories, options.DeferPrograms, options.Parses),
		lister:           options.Lister,
		listings:         map[string][]string{},
		frontendListings: map[string]frontendListing{},
		boundaries:       map[string]func(string) bool{},
		discovered:       map[string]workspaceList{},
		packagesByRoot:   map[string][][2]string{},
		probed:           map[string]bool{},
		rootByDirectory:  map[string]string{},

		unreadableManifests: map[string]bool{},
		probedScripts:       map[string]bool{},
	}
}

func (p *planner) note(message string) {
	if p.notes != nil {
		*p.notes = append(*p.notes, message)
	}
}

func (p *planner) childNote(message string) { p.note(message) }

// listFiles is listFiles(directory, exclude) of project-files.ts; a listing failure throws.
func (p *planner) listFiles(directory string, exclude []string) []string {
	key := directory + "\x00" + strings.Join(exclude, "\x00")
	if known, ok := p.listings[key]; ok {
		return known
	}
	if p.lister == nil {
		throw("workspace: no file lister")
	}
	listing, err := p.lister.List(ListRequest{Dir: directory, Exclude: slices.Clone(exclude)})
	if err != nil {
		throw(err.Error())
	}
	p.listings[key] = listing.Files
	return listing.Files
}

func run(body func()) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			thrown, isFailure := recovered.(failure)
			if !isFailure {
				panic(recovered)
			}
			err = errors.New(thrown.message)
		}
	}()
	body()
	return nil
}

// Discover plans `loadwise check` in cwd: the children it starts and, for the shared source child, the scan it runs.
func Discover(cwd string, options Options) (*Target, error) {
	p := newPlanner(cwd, options)
	target := &Target{Directory: resolveFrom(p.cwd, options.Project), Notes: []string{}}
	err := run(func() {
		selected := options.Checkers
		if selected == nil {
			selected = pillarOrder
		}
		ordered := []string{}
		for _, pillar := range pillarOrder {
			if slices.Contains(selected, pillar) {
				ordered = append(ordered, pillar)
			}
		}
		p = p.withWorkspaces(target.Directory, ordered)
		p.notes = &target.Notes
		children, commands := p.planChildren(target.Directory, ordered)
		target.Children = children
		if commands != nil {
			source := &Source{Commands: commands, Project: p.checkRelative(target.Directory), Notes: []string{}}
			p.notes = &source.Notes
			target.Source = source
			if failure := run(func() { p.planSource(source) }); failure != nil {
				target.SourceError = failure.Error()
			}
		}
		p.notes = &target.Notes
		p.noteIgnoredPackageConfigs(target.Directory)
	})
	return target, err
}

// withWorkspaces finds the packages of directory ahead of the steps that ask for them, while the repository is still being
// listed: finding them needs no listing. A search that fails or notes something is thrown away, so that the step that
// asks first reports it where it always has.
func (p *planner) withWorkspaces(directory string, selected []string) *planner {
	if !slices.ContainsFunc(selected, isSourcePillar) || len(p.options.Workspaces) > 0 || len(p.options.Files) > 0 {
		return p
	}
	early := newPlanner(p.cwd, p.options)
	notes, configs := []string{}, []string{}
	early.notes = &notes
	failed := caught(func() {
		if !early.fs.isDirectory(directory) {
			return
		}
		list := early.discoverWorkspaces(directory, nil)
		if len(list.packages)+len(list.withoutConfig) > 0 && early.projectConfig(directory, nil) != "" {
			early.configs.prepareRoot(directory, len(list.withoutConfig) > 0)
		}
		for _, found := range list.packages {
			configs = append(configs, found.Config)
		}
	})
	if failed || len(notes) > 0 {
		return p
	}
	if p.options.OnPackages != nil && len(configs) > 0 {
		p.options.OnPackages(configs)
	}
	return early
}

// DiscoverSource plans one source checker run, `<commands[0]> -p <options.Project> --with <commands[1:]>`.
func DiscoverSource(cwd string, options Options, commands []string) (*Source, error) {
	p := newPlanner(cwd, options)
	source := &Source{Commands: commands, Project: options.Project, Notes: []string{}}
	p.notes = &source.Notes
	err := run(func() { p.planSource(source) })
	return source, err
}

// PackagesAround returns a lookup of the ordered [name, directory] pairs of the monorepo around a folder, as
// workspacePackagesAround of workspaces.ts maps them. It reads each monorepo's packages once, and is not safe for
// concurrent use.
func PackagesAround(directories *planfiles.Directories) func(directory string) ([][2]string, error) {
	return PackagesAroundScan(directories, "", func(string) {})
}

// PackagesAroundScan is PackagesAround for a scan of root, whose own manifest must be readable; note receives a line for
// each other manifest that is not.
func PackagesAroundScan(directories *planfiles.Directories, root string, note func(line string)) func(directory string) ([][2]string, error) {
	p := newPlanner(root, Options{Directories: directories})
	return func(directory string) ([][2]string, error) {
		notes := []string{}
		p.notes = &notes
		var packages [][2]string
		err := run(func() { packages = p.workspacePackagesAround(directory) })
		for _, line := range notes {
			note(line)
		}
		return packages, err
	}
}

func (p *planner) isConfiglessDirectory(project string) bool {
	input := resolveFrom(p.cwd, project)
	return p.fs.isDirectory(input) && p.projectConfig(input, nil) == "" && p.coveringConfig(input) == ""
}

// planSource replays runCodeCheck and checkWithPillars of cli-scan.ts, or scanProjectSources of security/cli.ts for
// security alone, up to the engine requests.
func (p *planner) planSource(source *Source) {
	p.options.Project = source.Project
	commands := source.Commands
	primary := commands[0]
	supportsMarkup := slices.Contains(commands, "a11y") || slices.Contains(commands, "perf")
	workspace := p.workspaceTarget()
	source.Workspace = workspace
	readsMarkupOnly := len(p.options.Files) == 0 && p.isConfiglessDirectory(source.Project) &&
		(primary == "a11y" || supportsMarkup && p.mayHavePerfMarkup(resolveFrom(p.cwd, source.Project)))
	input := resolveFrom(p.cwd, source.Project)
	source.WorkspaceBoundaries = p.workspaceBoundaries
	var coverage *looseCoverage
	if workspace == nil && len(p.options.Files) == 0 {
		coverage = p.configlessCoverage(input, nil)
	}
	if coverage != nil && len(coverage.sources) > 0 {
		source.InferredFiles = coverage.sources
	}
	source.FilesOnly = slices.Equal(commands, []string{"sec"}) && workspace == nil && len(p.options.Files) == 0 &&
		p.isConfiglessDirectory(source.Project)
	switch {
	case workspace != nil:
		source.Directory = workspace.Directory
	case source.InferredFiles != nil || readsMarkupOnly || source.FilesOnly:
		source.Directory = input
	case len(p.options.Files) > 0:
		source.Directory = p.cwd
	default:
		source.Directory = filepath.Dir(p.resolveConfig(source.Project))
	}
	if coverage != nil && len(coverage.skippedSources) > 0 {
		if p.options.Fix {
			throw(missingNestedConfigError(input))
		}
		p.noteConfiglessCoverage(input, coverage.skippedSources)
	}
	if source.FilesOnly && coverage == nil {
		p.noteUnconfiguredSources(input)
	}
	withPerformance := slices.Contains(commands, "perf")
	if withPerformance && len(p.options.Files) == 0 {
		source.Markup = p.markupPayload("perf", workspace, isPerfMarkupFile)
	}
	if slices.Contains(commands, "a11y") && len(p.options.Files) == 0 {
		printed := len(source.Notes)
		source.AccessibilityMarkup = p.markupPayload("a11y", workspace, isMarkupFile)
		// Beside another checker, the child lists these files when it makes the accessibility report, so what a
		// first listing notes is printed then.
		if primary != "a11y" && source.AccessibilityMarkup != nil {
			source.AccessibilityMarkup.Notes = append(slices.Clone(source.Notes[printed:]), source.AccessibilityMarkup.Notes...)
			source.Notes = source.Notes[:printed]
		}
	}
	markupOnly := withPerformance && len(p.options.Files) == 0 && workspace == nil && source.InferredFiles == nil &&
		p.isConfiglessDirectory(source.Project) && p.mayHavePerfMarkup(source.Directory)
	source.SkipProgram = markupOnly || source.FilesOnly && source.InferredFiles == nil ||
		slices.Equal(commands, []string{"a11y"}) && p.lacksFrontend(source, workspace)
	// A scan that skips the program still leaves those components unread.
	if workspace != nil {
		source.ComponentsLeftOut = workspace.componentsLeftOut
	}
	if source.SkipProgram {
		if markupOnly {
			source.ScriptsLeftOut = p.noteMarkupOnly(input)
		}
		if coverage == nil && workspace == nil && len(p.options.Files) == 0 && slices.Contains(commands, "a11y") &&
			p.isConfiglessDirectory(source.Project) {
			source.ComponentsLeftOut = p.noteUncheckedComponents(input)
		}
		return
	}
	if workspace != nil {
		source.ScriptsLeftOut = workspace.scriptsLeftOut
	}
	switch {
	case source.InferredFiles != nil:
		source.Entries = []ScanEntry{}
		source.StandaloneFiles = source.InferredFiles
	case workspace != nil:
		source.Entries = p.workspaceEntries(workspace.Configs, workspace.Ownership)
		source.StandaloneFiles = workspace.StandaloneFiles
		source.StandaloneExcluded = workspace.SkippedSources
	case len(p.options.Files) > 0:
		source.Entries = []ScanEntry{}
	default:
		source.Entries = p.projectConfigs(source.Project)
	}
	source.StandaloneScope = p.workspaceSweepRoots(workspace)
	if len(p.options.Files) == 0 {
		source.Programs = p.planPrograms(source.Entries, source.StandaloneFiles)
	}
}

// lacksFrontend is skipsProgram of cli-scan.ts for `loadwise a11y`: a folder of plain markup, or a project or
// workspace without frontend sources, has no program to analyze. The scan also reads loose files outside the packages.
func (p *planner) lacksFrontend(source *Source, workspace *Workspace) bool {
	switch {
	case len(p.options.Files) > 0:
		return false
	case workspace != nil && workspace.ReadOnly && len(workspace.Configs) == 0:
		return !p.hasFrontendSources(workspace.Directory)
	case workspace != nil:
		return !slices.ContainsFunc(workspace.Packages, func(packaged Directory) bool {
			return p.hasFrontendSources(resolveFrom(p.cwd, packaged.Directory))
		}) && !p.holdsComponents(workspace.Directory, workspace.StandaloneFiles) &&
			!slices.ContainsFunc(p.workspaceSweepRoots(workspace), p.hasFrontendSources)
	case source.InferredFiles == nil && p.isConfiglessDirectory(source.Project):
		return true
	}
	return !p.hasFrontendSources(source.Directory)
}

// workspaceSweepRoots is cli-scan.ts workspaceSweepRoots.
func (p *planner) workspaceSweepRoots(workspace *Workspace) []string {
	if workspace == nil {
		return nil
	}
	if workspace.StandaloneScope != nil {
		return workspace.StandaloneScope
	}
	if len(p.options.Workspaces) > 0 || len(workspace.Configs) == 0 {
		roots := []string{}
		for _, config := range workspace.Configs {
			roots = append(roots, filepath.Dir(config))
		}
		return roots
	}
	return []string{workspace.Directory}
}
