// Port of lib/maintainability/analysis/analyze-source.ts.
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
type UnreadableSource string

func (file UnreadableSource) Error() string {
	return "Unable to read source: " + string(file)
}

// continuesUTF8 reports whether candidate lies in the continuation range lower to upper.
func continuesUTF8(candidate byte, lower byte, upper byte) bool {
	return candidate >= lower && candidate <= upper
}

// invalidUTF8Length is the length of the maximal subpart of an ill-formed UTF-8 sequence at the start of text, which
// the WHATWG decoder behind Buffer.toString('utf8') replaces with one U+FFFD.
func invalidUTF8Length(text string) int {
	lead := text[0]
	lowerSecond, upperSecond := byte(0x80), byte(0xBF)
	needed := 0
	switch {
	case lead >= 0xC2 && lead <= 0xDF:
		needed = 1
	case lead >= 0xE0 && lead <= 0xEF:
		needed = 2
		if lead == 0xE0 {
			lowerSecond = 0xA0
		} else if lead == 0xED {
			upperSecond = 0x9F
		}
	case lead >= 0xF0 && lead <= 0xF4:
		needed = 3
		if lead == 0xF0 {
			lowerSecond = 0x90
		} else if lead == 0xF4 {
			upperSecond = 0x8F
		}
	default:
		return 1
	}
	length := 1
	for length <= needed && length < len(text) {
		lower, upper := byte(0x80), byte(0xBF)
		if length == 1 {
			lower, upper = lowerSecond, upperSecond
		}
		if !continuesUTF8(text[length], lower, upper) {
			break
		}
		length++
	}
	return length
}

// decodeUTF8Lossily is `buffer.toString('utf8')`: every maximal ill-formed subpart becomes one U+FFFD, where
// strings.ToValidUTF8 would merge a run of them into one.
func decodeUTF8Lossily(text string) string {
	if utf8.ValidString(text) {
		return text
	}
	var decoded strings.Builder
	for index := 0; index < len(text); {
		character, width := utf8.DecodeRuneInString(text[index:])
		if character != utf8.RuneError || width != 1 {
			decoded.WriteString(text[index : index+width])
			index += width
			continue
		}
		decoded.WriteString("\uFFFD")
		index += invalidUTF8Length(text[index:])
	}
	return decoded.String()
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
		text = decodeUTF8Lossily(strings.TrimPrefix(text, utf8Mark))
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

// AnalyzeSource computes everything from one source file. text is nil when the file could not be read (TypeScript
// throws then; the port panics with the same message). Exactly one of the two results is non-nil: the unparsable
// variant or the analyzed one. options is the zero value for the TS default `{}`.
// Everything computed from one source file, as plain data so it can cross a thread boundary.
// `options.disk` is the file's byte size and whether it was UTF-16, which later steps need to treat
// it as the disk does.
// DEVIATION: the skeleton had no leading fileSystem parameter; the functions called below read the file system
// (test-path probes, package files, tsconfig), so the playbook's rule adds it.
func AnalyzeSource(fileSystem vfs.FS, root string, file string, text *string, resolve model.ModuleResolver, options model.AnalysisOptions) (*model.UnparsableSource, *model.AnalyzedSource) {
	parsed := parseSource(fileSystem, root, file, text, options)
	return parsed.finish(fileSystem, file, resolve, options)
}

// A worker hands the tree and its lazy checker to the scan owner together.
// Only a cold parallel scan computes facts before the resolver runs.
type parsedSource struct {
	source          *ast.SourceFile
	isolatedChecker func() *checker.Checker
	disk            model.DiskFacts
	parseErrors     []model.UnparsedError
	precomputed     *model.FileFacts
}

func parseSource(fileSystem vfs.FS, root, file string, text *string, options model.AnalysisOptions) parsedSource {
	if text == nil {
		panic(UnreadableSource(file))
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
	parsed := parsedSource{source: source, isolatedChecker: isolatedChecker, disk: disk}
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
		return &model.UnparsableSource{
			ParseErrors: parsed.parseErrors,
			Usage:       collectModuleUsage(source, file, resolve),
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
		facts = computeFileFacts(fileSystem, nil, isolatedChecker, source, file, sourceText, disk, options)
	}
	usage := collectModuleUsage(source, file, resolve)
	// Bundled output loads files by computed paths that say nothing about the project's own code.
	if facts.Generated {
		usage.DynamicUnresolved = []model.DynamicLoadSite{}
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
	findings = append(findings, facts.SizeFindings...)
	if cached == nil {
		findings = append(findings, rootunused.CheckUnusedBindingsOf(source, file, optionsOrEmpty, facts.Generated)...)
	} else {
		findings = append(findings, rootunused.CheckUnusedBindings(source, file, optionsOrEmpty)...)
	}
	findings = append(findings, quality.CheckStrayConsole(fileSystem, source, file, optionsOrEmpty, allowedConsoleMethods, resolve.Resolve)...)
	findings = append(findings, facts.HygieneFindings...)
	findings = append(findings, architecturequalitydata.CheckModernSyntaxWith(fileSystem, isolatedChecker, source, file, resolve.Resolve)...)
	sourceFacts := facts.SourceFacts
	if parsed.precomputed == nil {
		sourceFacts = withIdentifierIndex(sourceFacts, sourceText, disk, options.IndexIdentifiers)
	}
	analyzed := &model.AnalyzedSource{
		Generated:  facts.Generated,
		Bundled:    facts.Bundled,
		Duplicates: facts.Duplicates,
		Findings:   findings,
		Edges:      architecture.CollectEdges(source, file, resolve.Resolve, compilerOptions),
		ConstEnums: facts.ConstEnums,
		Usage:      usage,
		Facts:      sourceFacts,
	}
	if hasKey && cached == nil {
		analyzed.FreshFacts = &model.CachedFileFacts{Key: key, Facts: facts}
	}
	return nil, analyzed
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
func computeFileFacts(fileSystem vfs.FS, testPaths *analysis.TestPaths, isolatedChecker func() *checker.Checker, source *ast.SourceFile, file string, text string, disk model.DiskFacts, options model.AnalysisOptions) model.FileFacts {
	limits := options.Limits
	generated := analysis.GeneratedSource(source, file)
	var minimumBodyNodes *int
	var functionLimits *architecturequalitydata.FunctionLimits
	if limits != nil {
		minimumBodyNodes = limits.MinDuplicateNodes
		functionLimits = &architecturequalitydata.FunctionLimits{MaxDepth: limits.MaxDepth, MaxComplexity: limits.MaxComplexity}
	}
	bundled := maintanalysis.IsAttributedBundle(source, file)
	duplicates := analysis.ExtractImplementationsIn(testPaths, fileSystem, source, file, &generated, minimumBodyNodes)
	functionFindings := architecturequalitydata.AnalyzeFunctions(source, file, functionLimits)
	sizeFindings := []*rule.Finding{}
	sizeFindings = append(sizeFindings, analysis.CheckDeclarativeImports(source, file, options.DeclarativeRules)...)
	sizeFindings = append(sizeFindings, quality.CheckSizeLimitsIn(testPaths, fileSystem, source, file, limits, &generated)...)
	hygieneFindings := []*rule.Finding{}
	hygieneFindings = append(hygieneFindings, architecturequalitydata.CheckDeprecatedApis(source, file)...)
	hygieneFindings = append(hygieneFindings, quality.CheckTypeSafetyHygieneWithChecker(fileSystem, source, file, isolatedChecker)...)
	return model.FileFacts{
		Generated:        generated,
		Bundled:          bundled,
		Duplicates:       duplicates,
		FunctionFindings: functionFindings,
		SizeFindings:     sizeFindings,
		HygieneFindings:  hygieneFindings,
		ConstEnums:       architecture.ExportedConstEnums(source),
		SourceFacts:      factsOfSource(source, text, disk, false),
	}
}
