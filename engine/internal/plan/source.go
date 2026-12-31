package plan

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/rootowners"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/orm"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/cachedvfs"
)

// programJob is one TypeScript program to build and scan.
type programJob struct {
	index                     int
	config                    string
	roots                     []string
	inputs                    []string
	settings                  string
	workspacePackages         [][2]string
	virtualScripts            [][2]string
	sharesLibs                bool
	recordsSchemaToolingFiles bool
	enablesSchemaTooling      bool
	recordsEmails             bool
	sourceBytes               int
	// merges and skipOffset are the PendingProgram fields of program-merge.ts.
	merges     bool
	skipOffset int
}

// sourceRun replays the source child of check up to its first program request.
type sourceRun struct {
	options     Options
	check       *lwconfig.CheckOptions
	cwd         string
	getenv      func(string) string
	source      *workspace.Source
	concurrency concurrency
	resources   Resources
	timings     *PlanTimings
	// tree is the check's shared view of the working tree.
	tree *files.WorkingTree
	// parses are the configs the check parsed or is parsing.
	parses *tsconfig.SharedParses

	pillars       []string
	sharedPillars bool
	host          tsconfig.Host
	fileSystem    vfs.FS
	components    *sharedmisc.ComponentScripts
	// modelUsage is what the programs recorded about `security.models` declarations, in the order they merged.
	modelUsage     []json.RawMessage
	parsed         map[string]parsedConfig
	analyzesRoot   AnalyzesRoot
	onlyFiles      func(string) bool
	allowNoSources bool
	emptyJSConfig  bool
	packages       map[string][][2]string
	stats          *statCache
	packageOf      func(string) string
	// packagesAround finds the monorepo of a folder discovery did not plan a program for.
	packagesAround func(directory string) ([][2]string, error)

	configs                  map[string]bool
	notedBases               map[string]bool
	notedRootFiles           map[string]bool
	scopesWithoutJs          *jskit.Map[string, *perfanalysis.LeftOutScope]
	unpreparedSources        []string
	sharedLibs               bool
	usesReferences           bool
	sharesFilesAcrossConfigs bool
	tracksSchemaTooling      bool
	schemaToolingEnabled     bool
	analyzesSchemaTooling    bool
	pending                  []*programJob
	plannedPrograms          int
	notes                    *[]string
	request                  string

	// The fields below are the scan's state once Options.Engine runs its requests (source_engine.go).
	argv     []string
	noteKeys map[string]bool
	// pendingMarkup finishes the performance markup scan, which runs beside the first steps of the source scan; nil once
	// it is settled (settleMarkup).
	pendingMarkup      func()
	markupScans        sync.WaitGroup
	carrier            *scanCarrier
	skipped            *coveragenotes.SkippedFiles
	merged             *mergedScan
	printedWorkerLines map[string]bool
	standaloneRoots    *jskit.Set[string]
	sweepFiles         func(directory string) []string
	batchedConfigs     []BatchedConfig
	result             *SourceScan
	// sweepListing is startSweepListing's wait, nil when nothing is listed ahead.
	sweepListing func() map[string][]string
}

// mergedScan is the state of scanSources the programs' outcomes land in (MergeTargets of program-merge.ts).
type mergedScan struct {
	findings          []*rule.Finding
	referenceFindings *jskit.Map[string, *rule.Finding]
	scanned           *jskit.Set[string]
	unresolved        *jskit.Set[string]
	analyzerSkips     map[string][]model.SkippedFile
	emails            *perfanalysis.EmailProgramSet
	taint             taintTotals
	schemaTooling     schemaToolingRecords
}

type parsedConfig struct {
	parsed *tsconfig.Parsed
	err    error
}

// NoSourceFiles is what a source checker fails with when it finds nothing to scan.
const NoSourceFiles = "No JavaScript or TypeScript source files to check."

// securityAlone is true for `loadwise sec`, which reads less than a shared child with a security report does.
func (run *sourceRun) securityAlone() bool {
	return slices.Equal(run.source.Commands, []string{"sec"})
}

// stopScan unwinds the replay once the first program request is sent.
type stopScan struct{}

// plan adds the requests of the source child to child.
func (run *sourceRun) plan(child *Child) {
	source := run.source
	child.Notes = append(child.Notes, source.Notes...)
	run.notes = &child.Notes
	run.sharedPillars = len(source.Commands) >= 2
	run.pillars = sourcePillars(source.Commands)
	if run.options.Engine != nil {
		run.argv = child.Argv
		child.Source = run.execute()
		return
	}
	if source.Markup != nil && len(source.Markup.Files) > 0 {
		request, err := run.markupRequest(source.Markup)
		if err != nil {
			child.Err = &Error{Message: err.Error(), ExitCode: invalidInputCode}
			return
		}
		child.Requests = append(child.Requests, []byte(dumpScan(request)))
		run.allowNoSources = true
	}
	if source.SkipProgram {
		return
	}
	failure := run.replay()
	if run.request != "" {
		child.Requests = append(child.Requests, []byte(run.request))
		return
	}
	child.Err = failure
}

// sourcePillars are the pillars of the analyzers the child runs: sharedAnalyzers of cli-scan.ts for a shared run,
// analyzersByCommand for one checker.
func sourcePillars(commands []string) []string {
	if len(commands) == 1 {
		switch commands[0] {
		case "perf":
			return []string{performancePillar}
		case "rel":
			return []string{performancePillar, reliabilityPillar}
		case "a11y":
			return []string{accessibilityPillar}
		}
	}
	pillars := []string{}
	if slices.Contains(commands, "perf") || slices.Contains(commands, "rel") {
		pillars = append(pillars, performancePillar)
	}
	if slices.Contains(commands, "rel") {
		pillars = append(pillars, reliabilityPillar)
	}
	if slices.Contains(commands, "sec") {
		pillars = append(pillars, securityPillar)
	}
	if slices.Contains(commands, "a11y") {
		pillars = append(pillars, accessibilityPillar)
	}
	return pillars
}

// replay is prepareSourceScan and scanSources of projects.ts until the first request. The error is what ends the
// child before it sends one.
func (run *sourceRun) replay() (failure *Error) {
	defer func() {
		switch recovered := recover().(type) {
		case nil, stopScan:
		case *Error:
			failure = recovered
		default:
			panic(recovered)
		}
	}()
	run.prepare()
	run.scanSources()
	return nil
}

func throw(message string) {
	panic(&Error{Message: message, ExitCode: invalidInputCode})
}

func (run *sourceRun) prepare() {
	source := run.source
	source.Entries = withNativeExclusions(source.Entries)
	baseFS := run.options.FS
	if baseFS == nil {
		baseFS = observed.FS()
	}
	configs := make([]string, len(source.Entries))
	for index, entry := range source.Entries {
		configs[index] = entry.Config
	}
	run.host = run.parses.Host()
	run.fileSystem = cachedvfs.From(files.EntriesFS(baseFS, run.tree.Directories()))
	run.skipped = &coveragenotes.SkippedFiles{Entries: []model.SkippedFile{}}
	// The components name their skipped files relative to the working directory, which only the carrier knows.
	run.components = sharedmisc.NewComponentScripts(componentFiles{run.newCarrier()}, &run.skipped.Entries, func(file string) string {
		return canonicalFileName(filepath.ToSlash(file))
	})
	run.parsed = map[string]parsedConfig{}
	run.stats = newStatCache(run.tree.Directories())
	run.packageOf = oncePerFolder(perfcore.PackageDirectoryFinder(run.fileExists))
	run.packages = map[string][][2]string{}
	for _, program := range source.Programs {
		if program.Config != "" {
			run.packages[fileKey(filepath.Dir(program.Config))] = program.WorkspacePackages
		}
	}
	if !run.programsOnly() {
		run.onlyFiles = run.scanFilter()
	}
	run.analyzesSchemaTooling = slices.Contains(run.pillars, performancePillar)

	started := time.Now()
	parsed, errs := tsconfig.ParseAll(configs, run.host)
	for index, config := range configs {
		run.parsed[config] = parsedConfig{parsed: parsed[index], err: errs[index]}
	}
	run.timings.TSConfig += time.Since(started)

	started = time.Now()
	run.prefetchRoots(parsed)
	run.timings.Stats += time.Since(started)

	started = time.Now()
	owners := run.options.RootOwners
	if owners == nil {
		owners = rootowners.New
	}
	run.analyzesRoot = owners(source.Entries, func(config string) (*tsconfig.Parsed, error) {
		result := run.parseConfig(config)
		return result.parsed, result.err
	}, run.readFile)
	run.timings.RootOwners += time.Since(started)
}

// oncePerFolder asks packageOf, whose answer depends only on the folder of a file, about one file of each folder.
func oncePerFolder(packageOf func(file string) string) func(file string) string {
	packages := map[string]string{}
	return func(file string) string {
		folder := file[:strings.LastIndexAny(file, `/\`)+1]
		known, ok := packages[folder]
		if !ok {
			known = packageOf(file)
			packages[folder] = known
		}
		return known
	}
}

// prefetchRoots lists, on parallel workers, the folders of the entry configs' roots, which answers whether each root
// exists, its size and whether its folder holds a package.json.
func (run *sourceRun) prefetchRoots(parsed []*tsconfig.Parsed) {
	seen := map[string]bool{}
	folders := []string{}
	for _, config := range parsed {
		if config == nil {
			continue
		}
		for _, file := range config.FileNames {
			folder := filepath.Dir(resolveNative(file))
			if !seen[folder] {
				seen[folder] = true
				folders = append(folders, folder)
			}
		}
	}
	prefetch(folders, run.stats.list)
}

// prefetch runs visit over files on parallel workers, to fill the caches an ordered pass reads afterwards.
func prefetch(files []string, visit func(file string)) {
	workers := min(len(files), 4*runtime.GOMAXPROCS(0))
	if workers < 2 {
		for _, file := range files {
			visit(file)
		}
		return
	}
	var next atomic.Int64
	var group sync.WaitGroup
	for range workers {
		group.Go(func() {
			// This only fills caches: the ordered pass reads what is missing itself, and reports what fails there.
			defer func() { _ = recover() }()
			for index := next.Add(1) - 1; index < int64(len(files)); index = next.Add(1) - 1 {
				visit(files[index])
			}
		})
	}
	group.Wait()
}

// withNativeExclusions spells the excluded roots of each entry as fileKey does: the workspace package keys them by
// the lowercased parsed name, with `/` separators where Node resolves them to `\`.
func withNativeExclusions(entries []workspace.ScanEntry) []workspace.ScanEntry {
	result := slices.Clone(entries)
	for index, entry := range result {
		if entry.ExcludedRoots == nil {
			continue
		}
		keys := make(map[string]bool, len(entry.ExcludedRoots))
		for key, excluded := range entry.ExcludedRoots {
			keys[fileKey(key)] = excluded
		}
		result[index].ExcludedRoots = keys
	}
	return result
}

func (run *sourceRun) parseConfig(config string) parsedConfig {
	if known, ok := run.parsed[config]; ok {
		return known
	}
	started := time.Now()
	parsed, err := tsconfig.Parse(config, run.host)
	run.timings.TSConfig += time.Since(started)
	result := parsedConfig{parsed: parsed, err: err}
	run.parsed[config] = result
	return result
}

// readFile is the scan's readFile probe: a component's virtual script, else the file's text.
func (run *sourceRun) readFile(file string) (string, bool) {
	if text, ok := run.components.Read(file); ok {
		return text, true
	}
	return run.host.ReadFile(file)
}

// sizeOf is the size cacheFileStats reports: a regular file's size, else 0.
func (run *sourceRun) sizeOf(file string) int {
	return run.stats.stat(file).size
}

// fileExists is the scan's fileExists probe: a regular file, following links.
func (run *sourceRun) fileExists(file string) bool {
	return run.stats.stat(file).regular
}

func (run *sourceRun) note(line string) {
	*run.notes = append(*run.notes, line)
}

func (run *sourceRun) scanSources() {
	source := run.source
	run.configs = map[string]bool{}
	run.notedBases = map[string]bool{}
	run.notedRootFiles = map[string]bool{}
	run.scopesWithoutJs = jskit.NewMap[string, *perfanalysis.LeftOutScope]()
	// [project].flat(): no config for inferred files, the workspace's configs, else the one project.
	switch {
	case source.InferredFiles != nil:
	case source.Workspace != nil:
		run.sharesFilesAcrossConfigs = len(source.Workspace.Configs) > 1
	}
	run.tracksSchemaTooling = run.scansWholeProject() && !run.sharesFilesAcrossConfigs && run.analyzesSchemaTooling
	if len(source.Entries) > 1 || run.sharesFilesAcrossConfigs {
		run.sharedLibs = true
	}
	run.standaloneRoots = jskit.NewSet[string]()
	if slices.Contains(run.pillars, reliabilityPillar) {
		for _, root := range source.StandaloneScope {
			run.standaloneRoots.Add(root)
		}
	}
	for _, entry := range source.Entries {
		run.visitConfig(entry)
	}
	if run.programsOnly() {
		run.scopesWithoutJs = jskit.NewMap[string, *perfanalysis.LeftOutScope]()
		run.standaloneRoots = jskit.NewSet[string]()
		run.unpreparedSources = nil
	}
	if len(source.NamedFiles) > 0 {
		run.scanNamedFiles()
		return
	}
	if run.options.Engine != nil {
		run.sweepListing = run.startSweepListing()
		if listing := run.sweepListing; listing != nil {
			// The listings run git, which execute allows only until it returns.
			defer listing()
		}
	}
	run.runPending()
	leftOut := run.sweep()
	run.runPending()
	if run.options.Engine != nil {
		leftOut.Note()
		run.printCarrierNotes()
		run.finishScan()
	}
}

// isScanned is isScanned of scanSources: whether a program analyzed the file. Nothing is scanned before the first
// request when no engine runs them.
func (run *sourceRun) isScanned(file string) bool {
	return run.merged != nil && run.merged.scanned.Has(run.resolvedKey(file))
}

// sweep is the standalone scan of scanSources: JavaScript a config without allowJs left out, configless sources and
// the sources of unprepared folders.
func (run *sourceRun) sweep() perfanalysis.UnscannedJavaScriptResult {
	source := run.source
	var filesIn func(string) []string
	var fileSystem vfs.FS = run.fileSystem
	if run.options.Engine != nil {
		fileSystem = run.carrier
		filesIn = withoutAppleDouble(preferListed(run.sweepListing,
			perfanalysis.SourceSweepFiles(run.carrier, run.scopesWithoutJs, run.standaloneRoots, run.knownListings)))
		run.sweepFiles = filesIn
	}
	var lookup projectLookup
	if filesIn != nil && !run.programsOnly() {
		lookup = run.projectLookup()
	}
	keepJavaScript := func(scope, file string) bool {
		if run.onlyFiles != nil && !run.onlyFiles(file) {
			return false
		}
		if lookup == nil {
			return true
		}
		project, eligible := lookup(scope, file)
		// Let the nearest newly discovered config own its JavaScript roots.
		return eligible && (project == nil || !project.roots[run.resolvedKey(file)])
	}
	leftOut := perfanalysis.UnscannedJavaScript(fileSystem, run.scopesWithoutJs, run.isScanned, keepJavaScript, filesIn)
	files := []string{}
	swept := map[string]bool{}
	for _, file := range leftOut.Files {
		native := resolveNative(file)
		files = append(files, native)
		swept[native] = true
	}
	for _, file := range source.StandaloneFiles {
		if !run.isScanned(file) && (run.onlyFiles == nil || run.onlyFiles(file)) {
			files = append(files, file)
			swept[file] = true
		}
	}
	for _, file := range run.unpreparedSources {
		if !run.isScanned(file) && !swept[file] && (run.onlyFiles == nil || run.onlyFiles(file)) {
			files = append(files, file)
			swept[file] = true
		}
	}
	files = append(files, run.outsideProjects(filesIn, swept, lookup)...)
	run.scan(files, run.standaloneOptions(), func(string) bool { return true }, "")
	return leftOut
}

// standaloneOptions are the options of explicit files and left-out JavaScript; check always has a policy.
func (run *sourceRun) standaloneOptions() *tsconfig.Object {
	options := tsconfig.NewObject()
	options.Set("target", float64(9))
	options.Set("module", float64(199))
	options.Set("allowJs", true)
	options.Set("checkJs", false)
	options.Set("skipLibCheck", true)
	options.Set("jsx", float64(1))
	options.Set("strictNullChecks", true)
	return options
}

// nativeRealpath identifies a config reached through a link or a Windows junction, which filepath.EvalSymlinks
// leaves in place.
var nativeRealpath = observed.Realpath

func (run *sourceRun) visitConfig(entry workspace.ScanEntry) {
	filename := entry.Config
	canonical, err := nativeRealpath(filename)
	if err != nil {
		throw(err.Error())
	}
	if run.configs[canonical] {
		if entry.Companion {
			run.scopesWithoutJs.Delete(scopeOr(entry.Scope, filepath.Dir(filename)))
		}
		return
	}
	run.configs[canonical] = true
	result := run.parseConfig(filename)
	if result.err != nil {
		throw(result.err.Error())
	}
	parsed := result.parsed
	var missingBases []*tsconfig.Diagnostic
	for _, diagnostic := range parsed.Errors {
		if _, ok := tsconfig.MissingPackageBase(diagnostic); ok {
			missingBases = append(missingBases, diagnostic)
		}
	}
	compilerOptions := tsconfig.OptionsWithFallbackJsx(parsed, len(missingBases) > 0)
	allowsJs := allowsJavaScript(parsed.Options)
	broken := parsed.BrokenConfigs()
	run.noteBrokenConfigs(broken)
	sharedRoot := !entry.Explicit && run.source.Workspace != nil && filepath.Dir(filename) == run.source.Workspace.Directory &&
		(len(run.source.Workspace.Packages) > 1 || len(run.source.StandaloneFiles) > 0)
	blocking := parsed.BlockingErrors(run.blockingConfigErrors(parsed, missingBases, entry.Explicit, sharedRoot))
	if entry.Named {
		blocking = append(parsed.LostBases(), blocking...)
	}
	if len(blocking) > 0 {
		texts := make([]string, len(blocking))
		for index, diagnostic := range blocking {
			texts[index] = tsconfig.DiagnosticText(diagnostic)
		}
		throw(strings.Join(texts, "\n"))
	}
	run.noteMissingBases(missingBases, parsed, compilerOptions)
	run.noteIgnoredOptions(parsed.Ignored)

	var followed, unprepared []string
	var absent []tsconfig.BrokenConfig
	for _, reference := range parsed.ProjectReferences {
		path := tsconfig.ResolveProjectReferencePath(reference)
		_, err := observed.Stat(path)
		switch {
		case err != nil && tsconfig.IsGenerated(filepath.Dir(filename), path):
			unprepared = append(unprepared, path)
		case err != nil && len(broken) > 0:
			// A reference recovered from broken text may name nothing.
		case err != nil && !entry.Named:
			absent = append(absent, tsconfig.MissingConfig(filename, path))
		default:
			followed = append(followed, path)
		}
	}
	run.noteBrokenConfigs(absent)
	broken = append(broken, absent...)
	hasOwnSources := slices.ContainsFunc(parsed.FileNames, func(file string) bool {
		return (isSourceInput(file) || componentFileName.MatchString(file)) && run.fileExists(file)
	})
	checksFolder := len(unprepared) > 0 && len(followed) == 0 && !hasOwnSources
	if len(unprepared) > 0 {
		run.note(perfanalysis.UnpreparedReferencesNote(run.cwd, filename, unprepared, checksFolder))
	}
	if len(followed) > 0 {
		run.usesReferences = true
		run.sharedLibs = true
	}
	for _, reference := range followed {
		run.visitConfig(workspace.ScanEntry{Config: run.resolveConfig(reference), Scope: entry.Scope, Explicit: entry.Explicit})
	}
	if checksFolder {
		folder := perfanalysis.ConfigFolder{Config: filename, Explicit: entry.Explicit, ExcludedRoots: entry.ExcludedRoots}
		if entry.Scope != "" {
			scope := entry.Scope
			folder.Scope = &scope
		}
		for _, file := range perfanalysis.UnpreparedFolderSources(run.fileSystem, folder, sharedmisc.IsComponentFile) {
			run.unpreparedSources = append(run.unpreparedSources, resolveNative(file))
		}
	}
	run.recordJavaScriptBoundary(entry, allowsJs, checksFolder)
	rootFiles := run.existingRootFiles(filename, parsed.FileNames)
	if len(broken) > 0 && len(rootFiles) == 0 && len(followed) == 0 {
		rootFiles = run.existingRootFiles(filename, tsconfig.DefaultFileNames(filename, run.host))
	}
	if run.source.StandaloneScope == nil && slices.Contains(run.pillars, reliabilityPillar) && run.options.Engine != nil {
		sources := slices.DeleteFunc(slices.Clone(rootFiles), sharedmisc.IsComponentFile)
		visited := orm.VisitedConfig{Config: filename, Scope: entry.Scope, Explicit: entry.Explicit, FileNames: sources}
		for _, folder := range orm.SweptFolders(run.carrier, visited) {
			run.standaloneRoots.Add(resolveNative(folder))
		}
	}
	if entry.Companion {
		run.runPending()
	}
	if run.onlyFiles != nil {
		rootFiles = slices.DeleteFunc(rootFiles, func(file string) bool {
			return !declarationFile.MatchString(file) && !run.onlyFiles(file)
		})
	}
	// Without an engine nothing is scanned before the first request, so a companion's files are all new.
	analyzes := func(file string) bool {
		return (entry.Scope == "" || system.IsPathInsideOrEqual(entry.Scope, file)) &&
			(!entry.Companion || !run.isScanned(file)) && (len(entry.ExcludedRoots) == 0 || !entry.ExcludedRoots[fileKey(file)])
	}
	programConfig := filename
	if parsed.Unreadable() {
		// The engine cannot open it either.
		programConfig = ""
	}
	run.scan(rootFiles, compilerOptions, analyzes, programConfig)
}

func scopeOr(scope, fallback string) string {
	if scope != "" {
		return scope
	}
	return fallback
}

// allowsJavaScript is `options.allowJs ?? options.checkJs` as a condition.
func allowsJavaScript(options *tsconfig.Object) bool {
	value, _ := options.Get("allowJs")
	if !options.Defined("allowJs") {
		value, _ = options.Get("checkJs")
	}
	enabled, _ := value.(bool)
	return enabled
}

const (
	noInputsCode       = 18003
	emptyFilesListCode = 18002
)

// blockingConfigErrors is blockingConfigErrors of project-host.ts.
func (run *sourceRun) blockingConfigErrors(parsed *tsconfig.Parsed, missingBases []*tsconfig.Diagnostic, explicit, sharedRoot bool) []*tsconfig.Diagnostic {
	if len(parsed.Errors) > len(missingBases) {
		run.settleMarkup()
	}
	toleratesNoInputs := run.allowNoSources || !explicit
	var blocking []*tsconfig.Diagnostic
	for _, diagnostic := range parsed.Errors {
		switch {
		case slices.Contains(missingBases, diagnostic):
		case diagnostic.Code == noInputsCode:
			if !toleratesNoInputs {
				blocking = append(blocking, diagnostic)
			} else if !explicit && !run.allowNoSources {
				run.emptyJSConfig = run.emptyJSConfig || allowsJavaScript(parsed.Options)
				run.note(system.TerminalSafe("Note: " + tsconfig.DiagnosticText(diagnostic)))
			}
		case diagnostic.Code == emptyFilesListCode:
			if !run.allowNoSources && !sharedRoot {
				blocking = append(blocking, diagnostic)
			}
		default:
			blocking = append(blocking, diagnostic)
		}
	}
	return blocking
}

// noteBrokenConfigs lists each broken config as skipped input, so that no report of the scan looks complete.
func (run *sourceRun) noteBrokenConfigs(broken []tsconfig.BrokenConfig) {
	for _, config := range broken {
		coveragenotes.RecordSkippedFile(childSink{run}, run.skipped,
			model.SkippedFile{File: run.relativeToWorkingDirectory(config.File), Reason: config.Reason()}, config.Reason())
	}
}

// noteMissingBases is noteMissingBases of project-host.ts.
func (run *sourceRun) noteMissingBases(missingBases []*tsconfig.Diagnostic, parsed *tsconfig.Parsed, compilerOptions *tsconfig.Object) {
	for _, diagnostic := range missingBases {
		base, _ := tsconfig.MissingPackageBase(diagnostic)
		if run.notedBases[base] {
			continue
		}
		run.notedBases[base] = true
		jsx := ""
		if compilerOptions != parsed.Options {
			jsx = " and JSX enabled"
		}
		run.note(strings.TrimRight("Note: "+tsconfig.DiagnosticText(diagnostic)+" Checked with this config's own settings"+
			jsx+" until it is installed. "+tsconfig.GeneratedHint(base), " \t\n\r\v\f\u00a0\u2028\u2029\ufeff"))
	}
}

// noteIgnoredOptions names each unknown compiler option or value once, however many configs inherit it.
func (run *sourceRun) noteIgnoredOptions(ignored []*tsconfig.Diagnostic) {
	for _, diagnostic := range ignored {
		run.noteOnce(tsconfig.IgnoredNote(diagnostic))
	}
}

// resolveConfig is resolveConfig of source-inputs.ts for a project reference.
func (run *sourceRun) resolveConfig(reference string) string {
	absolute := resolveNative(reference)
	info, err := observed.Stat(absolute)
	if err == nil && info.Mode().IsRegular() {
		return absolute
	}
	if err != nil || !info.IsDir() {
		throw("Project config does not exist: " + reference)
	}
	for _, name := range []string{"tsconfig.json", "jsconfig.json"} {
		candidate := filepath.Join(absolute, name)
		if info, err := observed.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate
		}
	}
	throw("No tsconfig.json or jsconfig.json in " + reference + ". Pass source files explicitly.")
	return ""
}

// recordJavaScriptBoundary is recordJavaScriptBoundary of config-folder-scope.ts.
func (run *sourceRun) recordJavaScriptBoundary(entry workspace.ScanEntry, allowsJs, checksFolder bool) {
	scope := scopeOr(entry.Scope, filepath.Dir(entry.Config))
	if entry.Companion {
		run.scopesWithoutJs.Delete(scope)
		return
	}
	if allowsJs || checksFolder {
		return
	}
	leftOut, ok := run.scopesWithoutJs.Get(scope)
	if !ok {
		leftOut = &perfanalysis.LeftOutScope{Configs: []string{}, ChecksLeftOut: !entry.Explicit}
	}
	leftOut.Configs = append(leftOut.Configs, entry.Config)
	run.scopesWithoutJs.Set(scope, leftOut)
}

// existingRootFiles is existingRootFiles of config-root-files.ts.
func (run *sourceRun) existingRootFiles(config string, fileNames []string) []string {
	existing := make([]string, 0, len(fileNames))
	for _, file := range fileNames {
		if run.fileExists(file) {
			existing = append(existing, file)
			continue
		}
		if run.notedRootFiles[file] {
			continue
		}
		run.notedRootFiles[file] = true
		note := "Note: " + file + `, listed in the "files" of ` + resolveNative(config) + ", does not exist; checked the project without it."
		run.note(system.TerminalSafe(escapeLineBreaks(note)))
	}
	return existing
}

// scanFilter is scanFilter of cli-output.ts: the files the settings keep, and of those only the changed ones; nil keeps
// every file.
func (run *sourceRun) scanFilter() func(string) bool {
	cwd, changed, settings := run.cwd, run.check.IsChangedFile, run.check.Settings
	switch {
	case settings.HasIgnore():
		return func(file string) bool {
			native := resolveNative(file)
			return !settings.IsIgnored(cwd, native, false) && (changed == nil || changed(native))
		}
	case changed != nil:
		return func(file string) bool { return changed(resolveNative(file)) }
	}
	return nil
}
