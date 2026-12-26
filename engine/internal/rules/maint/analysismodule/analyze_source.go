package analysismodule

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/architecturequalitydata"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/quality"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	utf8Mark              = "\uFEFF"
	utf16LittleEndianMark = "\xff\xfe"
	utf16BigEndianMark    = "\xfe\xff"
)

// UnreadableSource identifies a source file that disappeared or became unreadable after inventory.
type UnreadableSource struct {
	File string
	// Code is the system's code of the failure, such as EACCES; empty when it is unknown.
	Code string
}

func (source UnreadableSource) Error() string {
	return "Unable to read source: " + source.File
}

// unreadableSource names a source of root that was just read without success, with the reason.
func unreadableSource(fileSystem vfs.FS, root, file string) UnreadableSource {
	_, code := rule.ReadFileOrFailure(fileSystem, platformJoin(root, file))
	return UnreadableSource{File: file, Code: code}
}

// ReadSourceFiles returns one entry per input, including files that could not be read.
func ReadSourceFiles(fileSystem vfs.FS, root string, files []string) []model.SourceRead {
	entries := make([]model.SourceRead, len(files))
	for index, file := range files {
		entries[index] = readSourceFile(fileSystem, platformJoin(root, file))
	}
	return entries
}

func readSourceFile(fileSystem vfs.FS, filename string) model.SourceRead {
	// Reading first lets the engine's file system answer the stat from the read.
	contents, readable := rule.ReadFileBytes(fileSystem, filename)
	info := fileSystem.Stat(filename)
	if info == nil || !info.Mode().IsRegular() || !readable {
		return model.SourceRead{}
	}
	size := len(contents)
	text := string(contents)
	// The compiler decodes UTF-16, but only the original byte order mark identifies it reliably.
	utf16 := strings.HasPrefix(text, utf16LittleEndianMark) || strings.HasPrefix(text, utf16BigEndianMark)
	if utf16 {
		text, readable = fileSystem.ReadFile(filename)
		if !readable {
			return model.SourceRead{}
		}
	} else {
		text = strings.TrimPrefix(text, utf8Mark)
		if !utf8.ValidString(text) {
			text = system.DecodeUTF8([]byte(text))
		}
	}
	return model.SourceRead{Text: &text, Size: &size, UTF16: utf16}
}

// optionsOf is `resolve.optionsFor(filename)`: nil when the resolver has no per-file options.
func optionsOf(resolve model.ModuleResolver, filename string) *core.CompilerOptions {
	if resolve.OptionsFor == nil {
		return nil
	}
	return resolve.OptionsFor(filename)
}

// SourceInput is one project file to analyze. Text is nil when the file could not be read.
type SourceInput struct {
	Root string
	File string
	Text *string
}

// AnalyzeSource computes everything from one source file. Its text is nil when the file could not be read (TypeScript
// throws then; the port panics with the same message). Exactly one of the two results is non-nil: the unparsable
// variant or the analyzed one. options is the zero value for the TS default `{}`.
// Everything computed from one source file, as plain data so it can cross a thread boundary.
// `options.disk` is the file's byte size and whether it was UTF-16, which later steps need to treat
// it as the disk does.
// DEVIATION: the skeleton had no leading fileSystem parameter; the functions called below read the file system
// (test-path probes, package files, tsconfig), so the playbook's rule adds it.
func AnalyzeSource(fileSystem vfs.FS, input SourceInput, resolve model.ModuleResolver, options model.AnalysisOptions) (*model.UnparsableSource, *model.AnalyzedSource) {
	parsed := parseSource(fileSystem, input.Root, input.File, input.Text, options)
	return parsed.finish(fileSystem, input.File, resolve, options)
}

// A worker hands the tree and its lazy checker to the scan owner together.
// Only a cold parallel scan computes facts before the resolver runs.
type parsedSource struct {
	root            string
	source          *ast.SourceFile
	isolatedChecker func() *checker.Checker
	disk            model.DiskFacts
	parseErrors     []model.UnparsedError
	precomputed     *model.FileFacts
}

func parseSource(fileSystem vfs.FS, root, file string, text *string, options model.AnalysisOptions) parsedSource {
	if text == nil {
		panic(unreadableSource(fileSystem, root, file))
	}
	sourceText := *text
	disk := model.DiskFacts{Size: len(sourceText)}
	if options.Disk != nil && options.Disk.Size != nil {
		disk = model.DiskFacts{Size: *options.Disk.Size, UTF16: options.Disk.UTF16}
	}
	filename := platformJoin(root, file)
	var source *ast.SourceFile
	if options.ParseFile != nil && (options.Disk == nil || !options.Disk.UTF16) && utf8.ValidString(sourceText) {
		source = options.ParseFile(filename, sourceText)
	}
	if source == nil {
		source = createSourceFile(filename, sourceText)
	}
	isolatedChecker := architecturequalitydata.IsolatedChecker(fileSystem, source)
	parsed := parsedSource{root: root, source: source, isolatedChecker: isolatedChecker, disk: disk}
	errors := coresyntaxast.RemainingSyntaxFailures(fileSystem, filename, source.Diagnostics(), coresyntaxast.LocateDiagnostic, &sourceText)
	if len(errors) > 0 {
		// One broken file, such as a deliberately invalid fixture, must not cost the report on the rest
		// of the project. Its imports are still read from the recovered tree, so the modules it uses
		// are not reported as unused.
		parseErrors := make([]model.UnparsedError, len(errors))
		for index, diagnostic := range errors {
			code := int(diagnostic.Code())
			line, character := tsx.ECMALineAndCharacter(source, diagnostic.Pos())
			message := coresyntaxast.SyntaxFailureMessage(source, diagnostic, nil)
			parseErrors[index] = model.UnparsedError{
				ParseError: file + ":" + strconv.Itoa(line+1) + ":" + strconv.Itoa(character+1) + " " + message,
				Code:       &code,
				Line:       &line,
			}
		}
		parsed.parseErrors = parseErrors
	}
	return parsed
}

func (parsed *parsedSource) finish(fileSystem vfs.FS, file string, resolve model.ModuleResolver, options model.AnalysisOptions) (*model.UnparsableSource, *model.AnalyzedSource) {
	source, disk, isolatedChecker := parsed.source, parsed.disk, parsed.isolatedChecker
	sourceText := source.Text()
	if len(parsed.parseErrors) > 0 {
		usage := collectModuleUsage(source, file, resolve)
		usage.Unparsed = true
		return &model.UnparsableSource{
			ParseErrors: parsed.parseErrors,
			Usage:       usage,
			Facts:       factsOfSource(source, sourceText, disk, options.IndexIdentifiers),
		}, nil
	}
	dataAccess, limits := options.DataAccess, options.Limits
	compilerOptions := optionsOf(resolve, source.FileName())
	accessFindings := []*rule.Finding{}
	if dataAccess != nil {
		accessFindings = architecturequalitydata.CheckDataAccess(source, file, resolve.Resolve, dataAccess, compilerOptions)
	}
	key := ""
	hasKey := options.CacheEnvironment != nil
	if hasKey {
		key = analysis.FactsKey(*options.CacheEnvironment, sourceText, disk, options)
	}
	var cached *model.FileFacts
	if hasKey && options.CachedFacts != nil && options.CachedFacts.Key == key {
		cached = &options.CachedFacts.Facts
	}
	var facts model.FileFacts
	if cached != nil {
		facts = *cached
	} else if parsed.precomputed != nil {
		facts = *parsed.precomputed
	} else {
		facts = computeFileFacts(analysis.TestProbe{FileSystem: fileSystem}, parsed, file, options)
	}
	usage := collectModuleUsage(source, file, resolve)
	// Bundled output loads files by computed paths that say nothing about the project's own code.
	if facts.Generated {
		usage.DynamicUnresolved, usage.NamedLoads = []model.DynamicLoadSite{}, nil
	}
	optionsOrEmpty := compilerOptions
	if optionsOrEmpty == nil {
		optionsOrEmpty = &core.CompilerOptions{}
	}
	var allowedConsoleMethods []string
	if limits != nil {
		allowedConsoleMethods = limits.AllowedConsoleMethods
	}
	findings := []*rule.Finding{}
	findings = append(findings, facts.FunctionFindings...)
	findings = append(findings, accessFindings...)
	sizeStart := len(findings)
	findings = append(findings, facts.SizeFindings...)
	// The base signature can change even when the implementation's file facts are cached.
	if len(facts.SizeFindings) > 0 && (limits == nil || limits.LongParameterCount == quality.DefaultLimits.LongParameterCount) {
		quality.ContextualizeInheritedSignatures(source, findings[sizeStart:], isolatedChecker, parsed.contractLoader(fileSystem, resolve.Resolve, options.ParseFile))
	}
	bindingOptions := jsxAsBuilt(fileSystem, source, optionsOrEmpty, options)
	if cached == nil {
		findings = append(findings, rootunused.CheckUnusedBindingsOf(source, file, bindingOptions, facts.Generated)...)
	} else {
		findings = append(findings, rootunused.CheckUnusedBindings(source, file, bindingOptions)...)
	}
	findings = append(findings, quality.CheckStrayConsole(fileSystem, source, file, quality.ConsolePolicy{
		Options: optionsOrEmpty, AllowedMethods: allowedConsoleMethods, ScanResolver: resolve.Resolve,
		LoggerFiles: options.LoggerFiles,
	})...)
	hygieneStart := len(findings)
	findings = append(findings, facts.HygieneFindings...)
	architecturequalitydata.ContextualizePunycodeImport(fileSystem, source, findings[hygieneStart:])
	findings = append(findings, architecturequalitydata.CheckModernSyntaxWith(fileSystem, isolatedChecker, source, file, resolve.Resolve)...)
	analysis.ContextualizeEmittedStyle(source, findings)
	analysis.ContextualizeVendoredModule(fileSystem, source, parsed.root, file, findings)
	sourceFacts := facts.SourceFacts
	if parsed.precomputed == nil {
		sourceFacts = withIdentifierIndex(sourceFacts, sourceText, disk, options.IndexIdentifiers)
	}
	analyzed := &model.AnalyzedSource{
		GenerationNotice: facts.Generated && analysis.HasGenerationNotice(source),
		Generated:        facts.Generated,
		Bundled:          facts.Bundled,
		Duplicates:       facts.Duplicates,
		Findings:         findings,
		Edges:            architecture.CollectEdges(source, file, resolve.Resolve, compilerOptions),
		ConstEnums:       facts.ConstEnums,
		Usage:            usage,
		Facts:            sourceFacts,
	}
	if hasKey && cached == nil {
		analyzed.FreshFacts = &model.CachedFileFacts{Key: key, Facts: facts}
	}
	return nil, analyzed
}

// Resolve only direct project imports. Multiple methods and bases in one file share a single parse.
func (parsed *parsedSource) contractLoader(files vfs.FS, resolve model.SpecifierResolver, parse func(string, string) *ast.SourceFile) func(*ast.Node) *ast.SourceFile {
	const maxContractFiles = 8
	const maxContractBytes = 256 * 1024
	loaded := make(map[string]*ast.SourceFile)
	return func(specifier *ast.Node) *ast.SourceFile {
		target, found := resolve(specifier.Text(), parsed.source.FileName(), specifier, nil)
		if !found {
			return nil
		}
		if source, known := loaded[target]; known {
			return source
		}
		if len(loaded) >= maxContractFiles {
			return nil
		}
		loaded[target] = nil
		filename := platformJoin(parsed.root, target)
		if info := files.Stat(filename); info == nil || !info.Mode().IsRegular() || info.Size() > maxContractBytes {
			return nil
		}
		text, readable := files.ReadFile(filename)
		if !readable || len(text) > maxContractBytes {
			return nil
		}
		if parse != nil {
			loaded[target] = parse(filename, text)
		}
		if loaded[target] == nil {
			loaded[target] = createSourceFile(filename, text)
		}
		return loaded[target]
	}
}

// jsxAsBuilt is the options with the classic JSX runtime when Babel, not the compiler, turns the file's JSX into calls
// that need React in scope.
func jsxAsBuilt(fileSystem vfs.FS, source *ast.SourceFile, options *core.CompilerOptions, built model.AnalysisOptions) *core.CompilerOptions {
	if factory := configuredFactory(fileSystem, source, built.ConfiguredJsxFactory); factory != "" {
		configured := options.Clone()
		configured.Jsx, configured.JsxFactory = core.JsxEmitReact, factory
		return configured
	}
	needsReactInScope := built.NeedsReactInScope
	automatic := options.Jsx == core.JsxEmitReactJSX || options.Jsx == core.JsxEmitReactJSXDev
	if !automatic || needsReactInScope == nil || !strings.Contains(source.Text(), "React") || !needsReactInScope(fileSystem, source.FileName()) {
		return options
	}
	classic := options.Clone()
	classic.Jsx = core.JsxEmitReact
	return classic
}

// Only a file with JSX depends on what its build compiles JSX to.
func configuredFactory(fileSystem vfs.FS, source *ast.SourceFile, factoryOf func(vfs.FS, string) string) string {
	if factoryOf == nil || (!strings.Contains(source.Text(), "</") && !strings.Contains(source.Text(), "/>")) {
		return ""
	}
	return factoryOf(fileSystem, source.FileName())
}

// factsOfSource is `sourceFacts(source, text, disk, options)` as the model's SourceFacts.
func factsOfSource(source *ast.SourceFile, text string, disk model.DiskFacts, indexIdentifiers bool) model.SourceFacts {
	result := maintanalysis.SourceFacts(source, text, maintanalysis.DiskFacts{Size: disk.Size, Utf16: disk.UTF16}, maintanalysis.SourceFactsOptions{IndexIdentifiers: indexIdentifiers})
	return model.SourceFacts{
		Placeholder:     result.Placeholder,
		RuntimeFolders:  result.RuntimeFolders,
		IdentifierIndex: result.IdentifierIndex,
	}
}

// The identifier index is as large as the file's text, so it is rebuilt from the text instead of cached.
func withIdentifierIndex(facts model.SourceFacts, text string, disk model.DiskFacts, indexIdentifiers bool) model.SourceFacts {
	if indexIdentifiers && !disk.UTF16 {
		index := maintanalysis.IdentifierIndexOf(text)
		facts.IdentifierIndex = &index
	}
	return facts
}

// Everything here depends only on the file's own text, its disk facts and the policy, never on how
// imports resolve, so it can be replayed from the facts cache. The order of the finding groups
// matches the report order of the uncached scan.
func computeFileFacts(probe analysis.TestProbe, parsed *parsedSource, file string, options model.AnalysisOptions) model.FileFacts {
	source, isolatedChecker := parsed.source, parsed.isolatedChecker
	limits := options.Limits
	generated := analysis.GeneratedSource(source, file)
	var minimumBodyNodes *int
	var functionLimits *architecturequalitydata.FunctionLimits
	if limits != nil {
		minimumBodyNodes = limits.MinDuplicateNodes
		functionLimits = &architecturequalitydata.FunctionLimits{MaxDepth: limits.MaxDepth, MaxComplexity: limits.MaxComplexity}
	}
	bundled := maintanalysis.IsAttributedBundle(source, file)
	duplicates := analysis.ExtractImplementationsIn(probe, source, file, &generated, minimumBodyNodes)
	functionFindings := architecturequalitydata.AnalyzeFunctions(source, file, functionLimits)
	sizeFindings := []*rule.Finding{}
	sizeFindings = append(sizeFindings, analysis.CheckDeclarativeImports(source, file, options.DeclarativeRules)...)
	sizeFindings = append(sizeFindings, quality.CheckSizeLimitsIn(probe, source, file, limits, &generated)...)
	hygieneFindings := []*rule.Finding{}
	hygieneFindings = append(hygieneFindings, architecturequalitydata.CheckDeprecatedApisIn(source, file, generated)...)
	hygieneFindings = append(hygieneFindings, quality.CheckTypeSafetyHygieneWithChecker(probe.FileSystem, source, file, isolatedChecker)...)
	return model.FileFacts{
		Generated:        generated,
		Bundled:          bundled,
		Duplicates:       duplicates,
		FunctionFindings: functionFindings,
		SizeFindings:     sizeFindings,
		HygieneFindings:  hygieneFindings,
		ConstEnums:       architecture.ExportedConstEnums(source),
		SourceFacts:      factsOfSource(source, source.Text(), parsed.disk, false),
	}
}
