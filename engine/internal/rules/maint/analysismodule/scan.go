package analysismodule

import (
	"errors"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/architecturequalitydata"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/quality"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/authorship"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// ScanHost supplies the services and language analysis of one scan.
type ScanHost struct {
	WorkerLimit int
	NewWorkerFS func() vfs.FS
	// Beside is what work beside the scan's owner reads and resolves through; nil when the host has no scan workers.
	Beside func() BesideOwner
	// ReadAhead reads a file into the cache the scan's file systems share; nil when they share none.
	ReadAhead      func(filename string)
	ParseFile      func(fileName string, text string) *ast.SourceFile
	ChangedFiles   []string
	NoteOnce       func(string, string)
	WithoutGit     bool
	Inventory      []string
	InventorySkips []model.SkippedFile
	// InventorySkippedLink is set when the client listed Inventory with this request's exclusions and ignore
	// tables, so the scan uses that listing instead of walking the tree again.
	InventorySkippedLink *bool
	Polyglot             model.PolyglotAnalysis
	CreateResolver       func(root string, files []string, declarations []string) model.ModuleResolver
	CreateFileResolver   func(root string, files []string) (model.ModuleResolver, func(string) model.ModuleResolver)
	LanguageOf           func(file string) (string, bool)
	RecordUnparsedFile   func(skippedFiles *[]model.SkippedFile, filename string, failures []model.UnparsedError, describe func(index int) (model.SkippedFile, string))
	NoteFlowSkips        func(skippedFiles []model.SkippedFile)

	// AwaitPolyglot, when set, replaces Polyglot: it blocks until an analysis running beside the scan is done.
	AwaitPolyglot func() (model.PolyglotAnalysis, error)
}

var (
	analyzableSourcePattern  = jsre.MustCompile(`\.[cm]?[jt]sx?$`, "i")
	declarationSourcePattern = jsre.MustCompile(`\.d\.[cm]?ts$`, "i")
	typescriptSourcePattern  = jsre.MustCompile(`\.[cm]?tsx?$`, "i")
)

// scanAnalysisOptions is ScanAnalysisOptions: the options of analyzeSource plus the per-file lookups the scan resolves
// on its own thread.
type scanAnalysisOptions struct {
	model.AnalysisOptions
	limitsFor      func(file string) model.AnalysisLimits
	cachedFactsFor func(file string) *model.CachedFileFacts
	testPaths      *analysis.TestPaths
}

func (analysisOptions scanAnalysisOptions) forFile(file string) model.AnalysisOptions {
	options := analysisOptions.AnalysisOptions
	if analysisOptions.limitsFor != nil {
		limits := analysisOptions.limitsFor(file)
		options.Limits = &limits
	}
	options.CachedFacts = nil
	if analysisOptions.cachedFactsFor != nil {
		options.CachedFacts = analysisOptions.cachedFactsFor(file)
	}
	return options
}

// Each worker keeps up to seven more parsed sources waiting, which bounds live syntax trees while the workers run
// ahead of the in-order owner when it waits on one slow file. With fewer, the workers run out of files to prepare
// behind a large one: on 20 cores one more each cost the check of n8n 1.2 s of 7.4 and three more 0.3 s, while fifteen
// more were no faster than seven.
const preparedSourcesPerWorker = 8

func analyzeFiles(fileSystem vfs.FS, host ScanHost, root string, jsFiles []string, analysisOptions scanAnalysisOptions) []model.SourceAnalysis {
	analysisOptions.ParseFile = host.ParseFile
	analysisOptions.JsxOptionsFor = (&maintanalysis.BabelJsx{}).OptionsFor
	// Joining a path to a root that needs no change is much cheaper, and each file takes several of those paths.
	root = platformNormalize(root)
	results := make([]model.SourceAnalysis, len(jsFiles))
	maxSources := runtime.GOMAXPROCS(0)
	count := min(host.WorkerLimit, maxSources, len(jsFiles))
	if count < 2 || host.NewWorkerFS == nil || analysisOptions.CacheEnvironment != nil || analysisOptions.cachedFactsFor != nil {
		resolve := host.CreateResolver(root, jsFiles, nil)
		for index, file := range jsFiles {
			options := analysisOptions.forFile(file)
			results[index].Failed = contain(func() {
				entry := readSourceFile(fileSystem, platformJoin(root, file))
				options.Disk = &entry
				results[index].Unparsable, results[index].Analyzed = AnalyzeSource(fileSystem, SourceInput{Root: root, File: file, Text: entry.Text}, resolve, options)
			})
		}
		return results
	}

	var resolve model.ModuleResolver
	var bind func(string) model.ModuleResolver
	if host.CreateFileResolver == nil {
		resolve = host.CreateResolver(root, jsFiles, nil)
	} else {
		resolve, bind = host.CreateFileResolver(root, jsFiles)
	}

	// Only the owner consults policy callbacks and the mutable project resolver.
	running := make(chan struct{}, count)
	count *= preparedSourcesPerWorker
	slots := make([]sourceSlot, count)
	// The goroutines are kept from file to file: walking a syntax tree grows a stack many times over, and a goroutine
	// of its own for each file would grow it again.
	tasks := make(chan func(), count)
	defer close(tasks)
	for range count {
		go func() {
			for task := range tasks {
				task()
			}
		}()
	}
	for index := range slots {
		slots[index].tasks = tasks
		slots[index].running = running
		slots[index].testPaths = analysisOptions.testPaths
	}
	defer readAhead(host, root, jsFiles)()
	started := 0
	defer func() {
		// A previous file may still be finishing when a later read or
		// configuration fails. Join every worker and prefer the earliest error.
		failure := recover()
		for index := range slots {
			slot := &slots[index]
			slot.done.Wait()
			if slot.failure != nil && slot.fileIndex < started {
				started, failure = slot.fileIndex, slot.failure
			}
		}
		if failure != nil {
			panic(failure)
		}
	}()
	// Prepare worker file systems and policy callbacks on the owner. A failure stops preparation of later
	// files, but earlier workers still finish before we report it.
	limit := len(jsFiles)
	var preparationFailure any
	nextOptions := func(slot *sourceSlot, index int) (options model.AnalysisOptions) {
		if index >= limit {
			return options
		}
		defer func() {
			if failure := recover(); failure != nil {
				limit, preparationFailure = index, failure
			}
		}()
		if slot.fileSystem == nil {
			slot.fileSystem = host.NewWorkerFS()
		}
		return analysisOptions.forFile(jsFiles[index])
	}
	for index := range slots {
		slot := &slots[index]
		options := nextOptions(slot, index)
		if index == limit {
			break
		}
		slot.start(root, jsFiles, index, options, nil)
	}
	for index, file := range jsFiles {
		if index == limit {
			panic(preparationFailure)
		}
		slot := &slots[index%count]
		slot.done.Wait()
		var finish func()
		switch {
		case slot.failure != nil:
			results[index].Failed = faultOf(slot.failure, slot.stack)
			slot.failure = nil
		// A malformed source may still have imports, but the serial analyzer never
		// asks for compiler options unless it resolves one of them.
		case bind == nil || len(slot.parsed.parseErrors) != 0:
			results[index].Failed = contain(func() {
				results[index].Unparsable, results[index].Analyzed = slot.parsed.finish(fileSystem, file, resolve, slot.options)
			})
		default:
			bound := bind(slot.parsed.source.FileName())
			finish = func() {
				results[index].Failed = contain(func() {
					results[index].Unparsable, results[index].Analyzed = slot.parsed.finish(slot.fileSystem, file, bound, slot.options)
				})
			}
		}
		started = index + 1
		next := index + count
		options := nextOptions(slot, next)
		if finish != nil || next < limit {
			slot.start(root, jsFiles[:limit], next, options, finish)
		}
	}
	return results
}

// readAhead reads the files in the order the workers want them, faster than they get to them. The scan keeps every
// source it read until it ends, so this only reads them earlier. The returned function waits for the readers.
func readAhead(host ScanHost, root string, files []string) func() {
	var readers parallel.Group
	if host.ReadAhead == nil {
		return readers.Wait
	}
	// Readers mostly wait on disk. On Windows, extra concurrent opens and closes
	// cost more than they hide once each worker has a dedicated reader.
	const readersPerWorker = 4
	readerCount := readersPerWorker * host.WorkerLimit
	if runtime.GOOS == "windows" {
		readerCount = host.WorkerLimit
	}
	var next atomic.Int64
	for range min(readerCount, len(files)) {
		readers.Go(func() {
			for index := next.Add(1) - 1; index < int64(len(files)); index = next.Add(1) - 1 {
				host.ReadAhead(platformJoin(root, files[index]))
			}
		})
	}
	return readers.Wait
}

type sourceSlot struct {
	tasks      chan<- func()
	fileSystem vfs.FS
	done       sync.WaitGroup
	fileIndex  int
	options    model.AnalysisOptions
	parsed     parsedSource
	// reading is reused from file to file. Like parsed it belongs to the slot's task, and to the owner between tasks.
	reading   maintanalysis.SourceReading
	failure   any
	stack     string
	running   chan struct{}
	testPaths *analysis.TestPaths
}

func (slot *sourceSlot) start(root string, files []string, index int, options model.AnalysisOptions, finish func()) {
	slot.done.Add(1)
	slot.tasks <- func() {
		defer slot.done.Done()
		// Preserve the engine's error handling and report the first failure in
		// file order even if another worker fails sooner.
		defer func() {
			if slot.failure = recover(); slot.failure != nil {
				slot.stack = string(debug.Stack())
			}
		}()
		slot.running <- struct{}{}
		holding := true
		defer func() {
			if holding {
				<-slot.running
			}
		}()
		if finish != nil {
			finish()
		}
		slot.parsed = parsedSource{}
		slot.reading.Release()
		if index >= len(files) {
			return
		}
		<-slot.running
		holding = false
		slot.fileIndex = index
		file := files[index]
		// Overlap source opens with preparation without holding a CPU worker slot
		// while waiting on disk I/O.
		entry := readSourceFile(slot.fileSystem, platformJoin(root, file))
		slot.running <- struct{}{}
		holding = true
		options.Disk = &entry
		slot.options = options
		parsed := parseSource(slot.fileSystem, SourceInput{Root: root, File: file, Text: entry.Text}, options, &slot.reading)
		if len(parsed.parseErrors) == 0 {
			facts := computeFileFacts(analysis.TestProbe{FileSystem: slot.fileSystem, Paths: slot.testPaths}, &parsed, file, options)
			facts.SourceFacts = withIdentifierIndex(facts.SourceFacts, parsed.source.Text(), parsed.disk, options.IndexIdentifiers)
			parsed.precomputed = &facts
		}
		slot.parsed = parsed
	}
}

// parseError reads "file:line:column message"; the skipped file is listed once so the run can no
// longer look like a pass.
func reportUnparsable(host ScanHost, root string, skippedFiles *[]model.SkippedFile, file string, parseErrors []model.UnparsedError) {
	host.RecordUnparsedFile(skippedFiles, platformJoin(root, file), parseErrors, func(index int) (model.SkippedFile, string) {
		parseError := parseErrors[index].ParseError
		reason := parseError[len(file)+1:]
		// Only a syntax error names a line right after the file. A failed parser or a size limit is not the file's fault.
		if strings.HasPrefix(reason, " ") {
			return model.SkippedFile{File: file, Reason: reason}, strings.TrimSuffix(parseError, ".") + ". Skipped that file."
		}
		return model.SkippedFile{File: file, Reason: reason}, parseError + " Skipped that file, which does not parse."
	})
}

func isAnalyzableSource(file string) bool {
	return analyzableSourcePattern.Test(file) && !declarationSourcePattern.Test(file)
}

func (host ScanHost) supportedScripts(files []string, skipped *[]model.SkippedFile) []string {
	return sharedmisc.SupportedScripts(files, func(file, reason string) {
		*skipped = append(*skipped, model.SkippedFile{File: file, Reason: reason})
		host.NoteOnce("maintainability-unsupported:"+file, system.TerminalSafe("Note: "+file+": "+reason+". Skipped it."))
	})
}

func isOtherSource(host ScanHost, file string) bool {
	_, isLanguage := host.LanguageOf(file)
	return isLanguage
}

func sourceCoverage(host ScanHost, input model.SourceCoverageInput) model.SourceCoverage {
	discoveredFiles := len(input.Inventory)
	scripts := input.JsFiles
	other := input.OtherSources
	if input.InScope != nil {
		discoveredFiles = len(filterFiles(input.Inventory, input.InScope))
		scripts = filterFiles(input.JsFiles, input.InScope)
		other = filterFiles(input.OtherSources, input.InScope)
	}
	languageCounts := jskit.NewMap[string, int]()
	for _, file := range scripts {
		language := "JavaScript"
		if typescriptSourcePattern.Test(file) {
			language = "TypeScript"
		}
		count, _ := languageCounts.Get(language)
		languageCounts.Set(language, count+1)
	}
	for _, file := range other {
		language, _ := host.LanguageOf(file)
		count, _ := languageCounts.Get(language)
		languageCounts.Set(language, count+1)
	}
	placementFiles := 0
	if input.PlacementRuleCount > 0 {
		placementFiles = discoveredFiles
	}
	resolvedInternalEdges := len(input.Edges)
	if input.InScope != nil {
		resolvedInternalEdges = 0
		for _, edge := range input.Edges {
			if input.InScope(edge.From) {
				resolvedInternalEdges++
			}
		}
	}
	return model.SourceCoverage{
		DiscoveredFiles:       discoveredFiles,
		ScannedFiles:          len(scripts) + len(other),
		DependencyFiles:       len(scripts),
		PlacementFiles:        placementFiles,
		ResolvedInternalEdges: resolvedInternalEdges,
		LanguageCounts:        languageCounts,
	}
}

// filterFiles is `files.filter(keep)`.
func filterFiles(files []string, keep func(file string) bool) []string {
	kept := []string{}
	for _, file := range files {
		if keep(file) {
			kept = append(kept, file)
		}
	}
	return kept
}

// scannedProject is the project one scan reads and the policy it applies.
type scannedProject struct {
	fileSystem vfs.FS
	host       ScanHost
	root       string
	policy     model.MaintainabilityPolicy
	configs    *configCache
	// scripts are the parsed scripts that several checks of one step read. A nil memo parses each time.
	scripts *rule.Memo[string, *ast.SourceFile]
}

// parseScript is the syntax tree of a file of the project, or nil when it cannot be read.
func (project scannedProject) parseScript(file string) *ast.SourceFile {
	absolute := platformJoin(project.root, file)
	parse := func() *ast.SourceFile { return parseScript(project.fileSystem, absolute) }
	if project.scripts == nil {
		return parse()
	}
	return project.scripts.Get(absolute, parse)
}

// projectFiles is every project-relative file and the two kinds the scan analyses.
type projectFiles struct {
	inventory    []string
	jsFiles      []string
	otherSources []string
}

// Declaration files are not analysed or reported, but what they import is still used.
func declarationUsages(project scannedProject, files projectFiles, identifierIndex *jskit.Map[string, string], onFault func(file string, failed *model.FailedSource)) []model.ModuleUsage {
	fileSystem, host, root := project.fileSystem, project.host, project.root
	inventory, jsFiles := files.inventory, files.jsFiles
	declarations := []string{}
	for _, file := range inventory {
		if declarationSourcePattern.Test(file) {
			declarations = append(declarations, file)
		}
	}
	if len(declarations) == 0 {
		return []model.ModuleUsage{}
	}
	resolve := host.CreateResolver(root, jsFiles, declarations)
	usages := []model.ModuleUsage{}
	for _, file := range declarations {
		failed := contain(func() {
			entry := readSourceFile(fileSystem, platformJoin(root, file))
			if entry.Text == nil {
				panic(unreadableSource(fileSystem, root, file))
			}
			if identifierIndex != nil && !entry.UTF16 {
				identifierIndex.Set(file, maintanalysis.IdentifierIndexOf(*entry.Text))
			}
			source := createSourceFile(platformJoin(root, file), *entry.Text)
			usages = append(usages, collectModuleUsage(source, file, resolve))
		})
		if failed != nil {
			onFault(file, failed)
		}
	}
	return usages
}

func attachContextualReasons(findings []*rule.Finding, known architecturequalitydata.ProjectSources) {
	known.PluginTypes = make(map[string]bool)
	kits := make(componentKits)
	for _, finding := range findings {
		reason := finding.String("contextualReason")
		if reason == "" {
			reason, _ = architecturequalitydata.SourceContext(known, finding)
		}
		if reason == "" && finding.RuleID() == "duplicate-implementation" && kits.installedCopy(known, finding) {
			reason = "The shadcn registry distributes this component as a separate copy. Review changes at its registry source."
		}
		if reason != "" {
			finding.Set("contextualReason", reason)
		}
	}
}

// The index serves private-method fixes, which only look outside a file when the package is
// private.
func createIdentifierIndex(fileSystem vfs.FS, root string, wanted bool) *jskit.Map[string, string] {
	if wanted && maintanalysis.IsPrivateManifest(fileSystem, platformJoin(root, "package.json")) {
		return jskit.NewMap[string, string]()
	}
	return nil
}

func reportUnparsablePolyglot(host ScanHost, root string, skippedFiles *[]model.SkippedFile, polyglot model.PolyglotAnalysis) {
	for _, unparsable := range polyglot.Unparsable {
		reportUnparsable(host, root, skippedFiles, unparsable.File, []model.UnparsedError{{ParseError: unparsable.ParseError}})
	}
}

func detectIgnoredAllSources(project scannedProject, jsFiles []string, otherSources []string) (bool, error) {
	fileSystem, root, policy, host := project.fileSystem, project.root, project.policy, project.host
	if len(jsFiles) > 0 || len(otherSources) > 0 || len(policy.Placement) > 0 {
		return false, nil
	}
	ignoredAllSources := false
	if policy.IsIgnored != nil {
		listed, err := host.listFiles(fileSystem, root, policy.Exclude, nil, nil)
		if err != nil {
			return false, err
		}
		for _, file := range listed {
			if isAnalyzableSource(file) || isOtherSource(host, file) {
				ignoredAllSources = true
				break
			}
		}
	}
	if ignoredAllSources {
		return true, nil
	}
	return false, errors.New(model.NoSupportedSources)
}

func completeRootScope(skippedLink bool, inScope func(file string) bool, policy model.MaintainabilityPolicy) bool {
	return !skippedLink && inScope == nil && policy.IsIgnored == nil && len(policy.Exclude) == 0
}

func applyExerciseContext(fileSystem vfs.FS, findings []*rule.Finding, evidence exerciseEvidence, snapshotIsCurrent func() bool) {
	if snapshotIsCurrent == nil {
		return
	}
	undocumented := false
	for _, finding := range findings {
		if finding.RuleID() == "duplicate-implementation" && finding.String("contextualReason") == "" {
			undocumented = true
			break
		}
	}
	if !undocumented {
		return
	}
	contextualizeExerciseDuplicates(fileSystem, findings, evidence, snapshotIsCurrent)
}

func checkPlacement(inventory []string, rules []model.PlacementRule) []*rule.Finding {
	placement := make([]*model.PlacementRule, len(rules))
	for index := range rules {
		placement[index] = &rules[index]
	}
	return rootunused.CheckPlacement(inventory, placement)
}

// Scan reads the project below root and reports what the maintainability rules find. The result is the SourceScan; the
// error is what the TypeScript throws for a directory with nothing to scan or an unlistable one.
func Scan(fileSystem vfs.FS, host ScanHost, root string, policy model.MaintainabilityPolicy, options model.ScanOptions) (model.SourceScan, error) {
	skippedFiles := slices.Clone(host.InventorySkips)
	coverage := &system.InventoryCoverage{SkippedFiles: &skippedFiles}
	inventory, err := host.scanInventory(fileSystem, root, policy, coverage)
	if err != nil {
		return model.SourceScan{}, err
	}
	completeScope := len(skippedFiles) == 0 && completeRootScope(coverage.SkippedLink, options.InScope, policy)

	jsFiles := filterFiles(inventory, isAnalyzableSource)
	otherSources := filterFiles(inventory, func(file string) bool { return isOtherSource(host, file) })
	project := scannedProject{fileSystem: fileSystem, host: host, root: root, policy: policy, configs: &configCache{}}
	files := projectFiles{inventory: inventory, jsFiles: jsFiles, otherSources: otherSources}
	if host.ChangedFiles != nil {
		return scanChanged(project, options, files, skippedFiles, completeScope)
	}
	ignoredAllSources, err := detectIgnoredAllSources(project, jsFiles, otherSources)
	if err != nil {
		return model.SourceScan{}, err
	}
	jsFiles = host.supportedScripts(jsFiles, &skippedFiles)
	lostImports := len(jsFiles) != len(files.jsFiles)
	files.jsFiles = jsFiles
	snapshotIsCurrent := host.exerciseSnapshot(fileSystem, root, inventory, completeScope && !lostImports)
	duplicates := analysis.CreateDuplicateIndexOn(fileSystem)
	edges := []model.ModuleEdge{}
	constEnums := jskit.NewMap[string, []string]()
	usages := []model.ModuleUsage{}
	findings := checkPlacement(inventory, policy.Placement)
	groups := architecturequalitydata.CreateSourceGroups()
	identifierIndex := createIdentifierIndex(fileSystem, root, options.IndexIdentifiers)
	fileFacts := jskit.NewMap[string, model.SourceFacts]()
	factsCache := analysis.OpenFactsCache(fileSystem, root, jsFiles)
	freshFacts := jskit.NewMap[string, model.CachedFileFacts]()
	analysisOptions := scanAnalysisOptions{
		AnalysisOptions: model.AnalysisOptions{
			DataAccess:       policy.DataAccess,
			DeclarativeRules: policy.DeclarativeRules,
			Limits:           &model.AnalysisLimits{SizeLimits: policy.Limits},
			IndexIdentifiers: identifierIndex != nil,
			LoggerFiles:      quality.ListLoggerFiles(root, inventory),
		},
		limitsFor: policy.LimitsFor,
		testPaths: &analysis.TestPaths{},
	}
	if factsCache != nil {
		environment := factsCache.Environment()
		analysisOptions.CacheEnvironment = &environment
		analysisOptions.cachedFactsFor = factsCache.Lookup
	}
	operatorScripts := startOperatorReferences(fileSystem, host, root, inventory, jsFiles)
	readDeclarationUsages := startDeclarationUsages(project, files, identifierIndex != nil)
	componentImports := startComponentImports(project, files, options)
	finishEntryPoints, abandonEntryPoints := startEntryPoints(project, files, analysisOptions.testPaths)
	defer abandonEntryPoints()
	analyses := analyzeFiles(fileSystem, host, root, jsFiles, analysisOptions)
	polyglot, err := host.awaitPolyglot()
	if err != nil {
		return model.SourceScan{}, err
	}
	defects := &fileDefects{host: host, skippedFiles: &skippedFiles, lostImports: lostImports}
	for index, file := range jsFiles {
		result := analyses[index]
		if result.Failed != nil {
			defects.record(file, result.Failed)
			continue
		}
		if result.Unparsable != nil {
			fileFacts.Set(file, result.Unparsable.Facts)
			if identifierIndex != nil && result.Unparsable.Facts.IdentifierIndex != nil {
				identifierIndex.Set(file, *result.Unparsable.Facts.IdentifierIndex)
			}
			reportUnparsable(host, root, &skippedFiles, file, result.Unparsable.ParseErrors)
			constEnums.Set(file, []string{})
			usages = append(usages, result.Unparsable.Usage)
			continue
		}
		analyzed := result.Analyzed
		fileFacts.Set(file, analyzed.Facts)
		if identifierIndex != nil && analyzed.Facts.IdentifierIndex != nil {
			identifierIndex.Set(file, *analyzed.Facts.IdentifierIndex)
		}
		if analyzed.FreshFacts != nil {
			freshFacts.Set(file, *analyzed.FreshFacts)
		}
		groups.Record(file, analyzed)
		duplicates.AddExtracted(file, analyzed.Duplicates)
		findings = append(findings, analyzed.Findings...)
		edges = append(edges, analyzed.Edges...)
		constEnums.Set(file, analyzed.ConstEnums)
		usages = append(usages, analyzed.Usage)
	}
	if factsCache != nil {
		factsCache.Save(jsFiles, freshFacts)
	}
	findings = append(findings, polyglot.Findings...)
	findings = append(findings, quality.CheckTsconfigStrictness(fileSystem, root, inventory)...)
	reportUnparsablePolyglot(host, root, &skippedFiles, polyglot)
	host.NoteFlowSkips(skippedFiles)
	findings = append(findings, distributionDuplicates(fileSystem, root, duplicates.Findings())...)
	findings = append(findings, analysis.CheckGraph(analysis.GraphInput{Files: jsFiles, Edges: edges, Boundaries: policy.Boundaries, ConstEnums: constEnums, GeneratedBarrel: analysis.GeneratedBarrel(fileSystem, root)})...)
	entryPoints := finishEntryPoints(fileFacts)
	entryPoints.OperatorScripts = operatorScripts()
	declarationUsage := readDeclarationUsages(identifierIndex, defects)
	declarations := make([]model.DeclarationUsage, len(declarationUsage))
	for index, usage := range declarationUsage {
		declarations[index] = usage.DeclarationUsage
	}
	applyExerciseContext(fileSystem, findings, exerciseEvidence{
		root:         root,
		inventory:    inventory,
		sourceFiles:  jsFiles,
		facts:        fileFacts,
		usages:       usages,
		declarations: declarations,
		entryPoints:  entryPoints,
		skipped:      skippedFiles,
	}, snapshotIsCurrent)
	// Nothing below reads these findings before their context is known.
	analysedFindings := len(findings)
	explainSources := startSourceContext(project, findings[:analysedFindings:analysedFindings], architecturequalitydata.ProjectSources{
		Root: root, Archived: architecturequalitydata.ArchivedCopies(append(append([]string{}, jsFiles...), otherSources...)),
		Generated: groups.Generated, Notices: groups.Notices, Bundles: groups.Bundles,
	}, inventory)
	if completeScope && len(jsFiles) > 0 && len(skippedFiles) == 0 {
		findings = append(findings, rootunused.CheckUnusedDependencies(fileSystem, root, rootunused.PackageInventory{Inventory: inventory, Usages: usages, Declarations: declarations})...)
	}
	var skippedRules []string
	// The imports of a file left out are unknown, so a module or export only it uses would be called unused.
	if !defects.lostImports {
		findings = append(findings, checkUnusedModules(project, files, options, componentImports, rootunused.UnusedModulesInput{
			Files:                jsFiles,
			Usages:               usages,
			Declarations:         declarations,
			IsEntryPoint:         entryPoints.IsEntryPoint,
			IsToolingFile:        entryPoints.IsToolingFile,
			FrameworkExports:     entryPoints.FrameworkExports,
			WorkspacePackages:    entryPoints.WorkspacePackages,
			WorkspaceEntries:     entryPoints.WorkspaceEntries,
			IsPrivateApplication: entryPoints.IsPrivateApplication,
			OperatorScripts:      &entryPoints.OperatorScripts,
			PackageReach:         packageReach(project, inventory),
			SiblingUsages:        append(entryPoints.SiblingUsages, platformFunctionImports(files, usages)...),
		})...)
	} else {
		skippedRules = enabledRules(options, "unreferenced-file", "unused-dependency", "unused-export")
	}
	explainSources(findings[analysedFindings:])
	explainImplicitUse(project, inventory, findings)
	explainHostExports(project, inventory, findings)
	explainKeptCode(project, inventory, jsFiles, usages, findings)
	if len(enabledRules(options, "unreferenced-file")) > 0 {
		explainLoadedByConfiguration(project, inventory, jsFiles, usages, findings)
		explainUnusedFiles(project, inventory, usages, findings)
	}
	result := model.SourceScan{
		SourceCoverage: sourceCoverage(host, model.SourceCoverageInput{
			Inventory:          inventory,
			JsFiles:            jsFiles,
			OtherSources:       otherSources,
			Edges:              edges,
			PlacementRuleCount: len(policy.Placement),
			InScope:            options.InScope,
		}),
		Findings:          findings,
		IgnoredAllSources: ignoredAllSources,
		IdentifierIndex:   identifierIndex,
		SkippedRules:      skippedRules,
		Defects:           defects.stacks,
	}
	if len(skippedFiles) > 0 {
		result.SkippedFiles = skippedFiles
	}
	return result, nil
}

// awaitPolyglot is called where the analysis is first needed, so that everything before it overlaps the analysis.
func (host ScanHost) awaitPolyglot() (model.PolyglotAnalysis, error) {
	if host.AwaitPolyglot == nil {
		return host.Polyglot, nil
	}
	return host.AwaitPolyglot()
}

func (host ScanHost) listFiles(fileSystem vfs.FS, root string, exclude []string, ignored func(string, bool) bool, coverage *system.InventoryCoverage) ([]string, error) {
	// Node already reported these directories. Keep them out of the inventory
	// even if they become readable before Go checks the remaining files.
	exclude = slices.Clip(exclude)
	for _, skipped := range host.InventorySkips {
		exclude = append(exclude, system.RelativePosix(root, skipped.File))
	}
	list := system.ListFiles
	if host.WithoutGit {
		list = system.ListFilesWithoutGit
	}
	return list(fileSystem, root, system.InventoryOptions{Exclude: exclude, IsIgnored: ignored, Coverage: coverage})
}

func (host ScanHost) scanInventory(fileSystem vfs.FS, root string, policy model.MaintainabilityPolicy, coverage *system.InventoryCoverage) ([]string, error) {
	if host.Inventory != nil && host.InventorySkippedLink != nil {
		coverage.SkippedLink = *host.InventorySkippedLink
		return host.Inventory, nil
	}
	inventory, err := host.listFiles(fileSystem, root, policy.Exclude, policy.IsIgnored, coverage)
	if err != nil {
		return nil, err
	}
	if host.Inventory != nil && !slices.Equal(inventory, host.Inventory) {
		return nil, errors.New("source inventory changed during maintainability scan")
	}
	return inventory, nil
}

// A changed-lines scan resolves against the whole project, but reads only changed sources.
func scanChanged(project scannedProject, options model.ScanOptions, files projectFiles, skipped []model.SkippedFile, completeScope bool) (model.SourceScan, error) {
	fileSystem, host, root, policy := project.fileSystem, project.host, project.root, project.policy
	inventory, sourceFiles, otherSources := files.inventory, files.jsFiles, files.otherSources
	changed := jskit.NewSet(host.ChangedFiles...)
	targets := filterFiles(sourceFiles, changed.Has)
	jskit.SortStrings(targets)
	targets = host.supportedScripts(targets, &skipped)
	polyglotTargets := filterFiles(otherSources, changed.Has)
	resolve := host.CreateResolver(root, sourceFiles, nil)
	entries := ReadSourceFiles(fileSystem, root, targets)
	findings := checkPlacement(inventory, policy.Placement)
	edges := []model.ModuleEdge{}
	constEnums := jskit.NewMap[string, []string]()
	groups := architecturequalitydata.CreateSourceGroups()
	babel := &maintanalysis.BabelJsx{}
	defects := &fileDefects{host: host, skippedFiles: &skipped}
	loggerFiles := quality.ListLoggerFiles(root, inventory)
	for index, file := range targets {
		limits := model.AnalysisLimits{SizeLimits: policy.Limits}
		if policy.LimitsFor != nil {
			limits = policy.LimitsFor(file)
		}
		var unparsable *model.UnparsableSource
		var analyzed *model.AnalyzedSource
		failed := contain(func() {
			unparsable, analyzed = AnalyzeSource(fileSystem, SourceInput{Root: root, File: file, Text: entries[index].Text}, resolve, model.AnalysisOptions{
				Disk: &entries[index], Limits: &limits,
				DataAccess: policy.DataAccess, DeclarativeRules: policy.DeclarativeRules,
				JsxOptionsFor: babel.OptionsFor, LoggerFiles: loggerFiles,
			})
		})
		if failed != nil {
			defects.record(file, failed)
			continue
		}
		if unparsable != nil {
			reportUnparsable(host, root, &skipped, file, unparsable.ParseErrors)
			continue
		}
		groups.Record(file, analyzed)
		findings = append(findings, analyzed.Findings...)
		edges = append(edges, analyzed.Edges...)
		constEnums.Set(file, analyzed.ConstEnums)
	}
	polyglot, err := host.awaitPolyglot()
	if err != nil {
		return model.SourceScan{}, err
	}
	findings = append(findings, polyglot.Findings...)
	findings = append(findings, quality.CheckTsconfigStrictnessOf(fileSystem, root, filterFiles(inventory, changed.Has), inventory)...)
	reportUnparsablePolyglot(host, root, &skipped, polyglot)
	host.NoteFlowSkips(skipped)
	dependenciesChecked := completeScope && len(sourceFiles) > 0 && len(skipped) == 0
	wholeGraph := constEnums.Len() == len(sourceFiles)
	skippedRules, partialRules := changedCoverage(host, options, dependenciesChecked, wholeGraph)
	findings = append(findings, analysis.CheckGraph(analysis.GraphInput{Files: sourceFiles, Edges: edges, Boundaries: policy.Boundaries, ConstEnums: constEnums, GeneratedBarrel: analysis.GeneratedBarrel(fileSystem, root)})...)
	attachContextualReasons(findings, architecturequalitydata.ProjectSources{
		Files: fileSystem, Root: root, Archived: architecturequalitydata.ArchivedCopies(inventory),
		Generated: groups.Generated, Notices: groups.Notices, Bundles: groups.Bundles,
	})
	authorship.NewJudge(fileSystem, root, func() []string { return inventory }).Contextualize(findings, host.WorkerLimit)
	return model.SourceScan{
		SourceCoverage: sourceCoverage(host, model.SourceCoverageInput{
			Inventory: inventory, JsFiles: targets, OtherSources: polyglotTargets,
			Edges: edges, PlacementRuleCount: len(policy.Placement), InScope: options.InScope,
		}),
		Findings: findings, SkippedFiles: skipped, SkippedRules: skippedRules, PartialRules: partialRules,
		Defects: defects.stacks,
	}, nil
}

// enabledRules are the ids the run may report.
func enabledRules(options model.ScanOptions, ids ...string) []string {
	return slices.DeleteFunc(ids, func(id string) bool { return options.MayEnableRule != nil && !options.MayEnableRule(id) })
}

func changedCoverage(host ScanHost, options model.ScanOptions, dependenciesChecked, wholeGraph bool) (skipped, partial []string) {
	for _, id := range enabledRules(options, "duplicate-implementation", "unreferenced-file", "unused-dependency", "unused-export") {
		if id != "unused-dependency" || dependenciesChecked {
			skipped = append(skipped, id)
		}
	}
	missed := []string{}
	if len(skipped) > 0 {
		missed = append(missed, "rules that need every file ("+strings.Join(skipped, ", ")+")")
	}
	if !wholeGraph && len(enabledRules(options, "dependency-cycle")) > 0 {
		partial = append(partial, "dependency-cycle")
		missed = append(missed, "dependency cycles that pass through unchanged files")
	}
	if len(missed) > 0 {
		host.NoteOnce("maintainability-changed-cross-file-rules", "Note: the changed-lines maintainability scan skipped "+strings.Join(missed, " and ")+". Run a full scan to include them.")
	}
	return skipped, partial
}
