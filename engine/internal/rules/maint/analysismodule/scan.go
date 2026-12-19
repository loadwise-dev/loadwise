// Port of lib/maintainability/scan.ts.
package analysismodule

import (
	"errors"

	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/maint/analysis"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/maint/architecturequalitydata"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/maint/quality"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/maint/rootunused"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/maintanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

// Starting a thread and loading TypeScript in it costs more than analysing a small project. The Go port analyses the
// files one after the other (the worker pool, LOADWISE_MAINT_WORKERS and the batch size belong to Node's worker
// threads), so the threshold of PARALLEL_FROM_FILES (600 files) has no counterpart.

// scanHost is what the scan takes from code that stays in Node: the module resolver of lib/maintainability/cli/inputs.ts,
// the non-JavaScript analysis and language table of lib/maintainability/polyglot.ts, and the skipped-file bookkeeping of
// lib/shared/reporting/flow-skips.ts.
// TODO(F-scan-program): Node supplies these; the engine reply must carry the notes recordUnparsedFile and noteFlowSkips
// print.
type scanHost struct {
	// createResolver is createResolver(root, files, declarationFiles).
	createResolver func(root string, files []string, declarationFiles []string) model.ModuleResolver
	// analyzePolyglot is analyzePolyglot({ root, files, parameterLimit }).
	analyzePolyglot func(root string, files []string, parameterLimit func(file string) int) model.PolyglotAnalysis
	// languageOf is `nonJsLanguages[extension]`; ok is false for an extension that is not an own key.
	languageOf func(extension string) (language string, ok bool)
	// recordUnparsedFile is recordUnparsedFile(skippedFiles, filename, failures, describe).
	recordUnparsedFile func(skippedFiles *[]model.SkippedFile, filename string, failures []model.UnparsedError, describe func(index int) (skipped model.SkippedFile, note string))
	// noteFlowSkips is noteFlowSkips(skippedFiles).
	noteFlowSkips func(skippedFiles []model.SkippedFile)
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
}

// An unreadable file stops the scan immediately; an unparsable one comes back with parseErrors for
// the caller to skip.
func analyzeSequentially(fileSystem vfs.FS, host scanHost, root string, jsFiles []string, analysisOptions scanAnalysisOptions) []model.SourceAnalysis {
	resolve := host.createResolver(root, jsFiles, nil)
	entries := ReadSourceFiles(fileSystem, root, jsFiles)
	results := make([]model.SourceAnalysis, len(jsFiles))
	for index, file := range jsFiles {
		options := analysisOptions.AnalysisOptions
		if analysisOptions.limitsFor != nil {
			limits := analysisOptions.limitsFor(file)
			options.Limits = &limits
		}
		options.Disk = &entries[index]
		options.CachedFacts = nil
		if analysisOptions.cachedFactsFor != nil {
			options.CachedFacts = analysisOptions.cachedFactsFor(file)
		}
		unparsable, analyzed := AnalyzeSource(fileSystem, root, file, entries[index].Text, resolve, options)
		results[index] = model.SourceAnalysis{Unparsable: unparsable, Analyzed: analyzed}
	}
	return results
}

// analyzeFiles: the TypeScript moves a project of parallelFrom files or more onto worker threads; the port always
// analyses sequentially.
func analyzeFiles(fileSystem vfs.FS, host scanHost, root string, jsFiles []string, analysisOptions scanAnalysisOptions) []model.SourceAnalysis {
	return analyzeSequentially(fileSystem, host, root, jsFiles, analysisOptions)
}

// parseError reads "file:line:column message"; the skipped file is listed once so the run can no
// longer look like a pass.
func reportUnparsable(host scanHost, root string, skippedFiles *[]model.SkippedFile, file string, parseErrors []model.UnparsedError) {
	host.recordUnparsedFile(skippedFiles, platformJoin(root, file), parseErrors, func(index int) (model.SkippedFile, string) {
		parseError := parseErrors[index].ParseError
		reason := parseError[len(file)+1:]
		return model.SkippedFile{File: file, Reason: reason}, parseError + " Skipped that file, which does not parse."
	})
}

func isAnalyzableSource(file string) bool {
	return analyzableSourcePattern.Test(file) && !declarationSourcePattern.Test(file)
}

func isOtherSource(host scanHost, file string) bool {
	_, isLanguage := host.languageOf(jskit.ToLowerCase(posixExtname(file)))
	return isLanguage
}

func sourceCoverage(host scanHost, input model.SourceCoverageInput) model.SourceCoverage {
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
		language, _ := host.languageOf(jskit.ToLowerCase(posixExtname(file)))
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

// Declaration files are not analysed or reported, but what they import is still used.
func declarationUsages(fileSystem vfs.FS, host scanHost, root string, inventory []string, jsFiles []string, identifierIndex *jskit.Map[string, string]) []model.ModuleUsage {
	declarations := []string{}
	for _, file := range inventory {
		if declarationSourcePattern.Test(file) {
			declarations = append(declarations, file)
		}
	}
	if len(declarations) == 0 {
		return []model.ModuleUsage{}
	}
	resolve := host.createResolver(root, jsFiles, declarations)
	entries := ReadSourceFiles(fileSystem, root, declarations)
	usages := []model.ModuleUsage{}
	for index, file := range declarations {
		entry := entries[index]
		if entry.Text == nil {
			continue
		}
		if identifierIndex != nil && !entry.UTF16 {
			identifierIndex.Set(file, maintanalysis.IdentifierIndexOf(*entry.Text))
		}
		source := createSourceFile(platformJoin(root, file), *entry.Text)
		usages = append(usages, collectModuleUsage(source, file, resolve))
	}
	return usages
}

func attachContextualReasons(fileSystem vfs.FS, root string, findings []*rule.Finding, snapshots *jskit.Set[string], generated *jskit.Set[string], bundles *jskit.Set[string]) {
	for _, finding := range findings {
		reason := finding.String("contextualReason")
		if reason == "" {
			reason, _ = architecturequalitydata.SourceContext(fileSystem, finding, snapshots, generated, root, bundles)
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

func reportUnparsablePolyglot(host scanHost, root string, skippedFiles *[]model.SkippedFile, polyglot model.PolyglotAnalysis) {
	for _, unparsable := range polyglot.Unparsable {
		reportUnparsable(host, root, skippedFiles, unparsable.File, []model.UnparsedError{{ParseError: unparsable.ParseError}})
	}
}

// analysesWithPolyglot starts the non-JavaScript analysis before the JavaScript one, as the TypeScript does.
func analyzeWithPolyglot(fileSystem vfs.FS, host scanHost, root string, jsFiles []string, otherSources []string, options scanAnalysisOptions) ([]model.SourceAnalysis, model.PolyglotAnalysis) {
	polyglot := host.analyzePolyglot(root, otherSources, func(file string) int {
		if options.limitsFor != nil {
			return options.limitsFor(file).LongParameterCount
		}
		if options.Limits != nil {
			return options.Limits.LongParameterCount
		}
		return quality.DefaultLimits.LongParameterCount
	})
	return analyzeFiles(fileSystem, host, root, jsFiles, options), polyglot
}

func detectIgnoredAllSources(fileSystem vfs.FS, root string, policy model.MaintainabilityPolicy, host scanHost, jsFiles []string, otherSources []string) (bool, error) {
	if len(jsFiles) > 0 || len(otherSources) > 0 || len(policy.Placement) > 0 {
		return false, nil
	}
	ignoredAllSources := false
	if policy.IsIgnored != nil {
		listed, err := system.ListFiles(fileSystem, root, policy.Exclude, nil, nil, nil)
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
	return false, errors.New("No supported source files or placement rules in this directory. Use --graph for a dependency graph from another language.")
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

// scan reads the project below root and reports what the maintainability rules find. The result is the SourceScan; the
// error is what the TypeScript throws for a directory with nothing to scan or an unlistable one.
func scan(fileSystem vfs.FS, host scanHost, root string, policy model.MaintainabilityPolicy, options model.ScanOptions) (model.SourceScan, error) {
	skippedFiles := []model.SkippedFile{}
	coverage := &system.InventoryCoverage{SkippedFiles: &skippedFiles}
	inventory, err := system.ListFiles(fileSystem, root, policy.Exclude, policy.IsIgnored, nil, coverage)
	if err != nil {
		return model.SourceScan{}, err
	}
	completeScope := len(skippedFiles) == 0 && completeRootScope(coverage.SkippedLink, options.InScope, policy)
	snapshotIsCurrent := exerciseSnapshot(fileSystem, root, inventory, completeScope)
	jsFiles := filterFiles(inventory, isAnalyzableSource)
	otherSources := filterFiles(inventory, func(file string) bool { return isOtherSource(host, file) })
	ignoredAllSources, err := detectIgnoredAllSources(fileSystem, root, policy, host, jsFiles, otherSources)
	if err != nil {
		return model.SourceScan{}, err
	}
	duplicates := analysis.CreateDuplicateIndex()
	edges := []model.ModuleEdge{}
	constEnums := jskit.NewMap[string, []string]()
	usages := []model.ModuleUsage{}
	placement := make([]*model.PlacementRule, len(policy.Placement))
	for index := range policy.Placement {
		placement[index] = &policy.Placement[index]
	}
	findings := rootunused.CheckPlacement(inventory, placement)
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
		},
		limitsFor: policy.LimitsFor,
	}
	if factsCache != nil {
		environment := factsCache.Environment()
		analysisOptions.CacheEnvironment = &environment
		analysisOptions.cachedFactsFor = factsCache.Lookup
	}
	analyses, polyglot := analyzeWithPolyglot(fileSystem, host, root, jsFiles, otherSources, analysisOptions)
	for index, file := range jsFiles {
		result := analyses[index]
		if result.Failed != nil {
			return model.SourceScan{}, errors.New(result.Failed.Failure)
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
	host.noteFlowSkips(skippedFiles)
	findings = append(findings, duplicates.Findings()...)
	findings = append(findings, analysis.CheckGraph(analysis.GraphInput{Files: jsFiles, Edges: edges, Boundaries: policy.Boundaries, ConstEnums: constEnums})...)
	entryPoints := createEntryPoints(fileSystem, root, inventory, jsFiles, fileFacts)
	declarationUsage := declarationUsages(fileSystem, host, root, inventory, jsFiles, identifierIndex)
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
	if completeScope && len(jsFiles) > 0 && len(skippedFiles) == 0 {
		findings = append(findings, rootunused.CheckUnusedDependencies(fileSystem, root, rootunused.PackageInventory{Inventory: inventory, Usages: usages, Declarations: declarations})...)
	}
	findings = append(findings, rootunused.CheckUnusedModules(rootunused.UnusedModulesInput{
		Files:                jsFiles,
		Usages:               usages,
		Declarations:         declarations,
		IsEntryPoint:         entryPoints.IsEntryPoint,
		IsToolingFile:        entryPoints.IsToolingFile,
		WorkspacePackages:    entryPoints.WorkspacePackages,
		WorkspaceEntries:     entryPoints.WorkspaceEntries,
		IsPrivateApplication: entryPoints.IsPrivateApplication,
		OperatorScripts:      &rootunused.OperatorScripts{Commands: entryPoints.OperatorScripts.Commands, Mentions: entryPoints.OperatorScripts.Mentions},
		SiblingUsages:        entryPoints.SiblingUsages,
	})...)
	snapshots := architecturequalitydata.ArchivedCopies(append(append([]string{}, jsFiles...), otherSources...))
	attachContextualReasons(fileSystem, root, findings, snapshots, groups.Generated, groups.Bundles)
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
	}
	if len(skippedFiles) > 0 {
		result.SkippedFiles = skippedFiles
	}
	return result, nil
}
