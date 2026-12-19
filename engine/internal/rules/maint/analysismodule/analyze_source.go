// Port of lib/maintainability/analysis/analyze-source.ts.
package analysismodule

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/maint/analysis"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/maint/architecturequalitydata"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/maint/quality"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/maint/rootunused"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/architecture"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/maintanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// The TypeScript reads up to READ_CONCURRENCY files at once; the result order is the order of the files either way,
// so the port reads them one after the other.

// utf8ByteOrderMarkLength is the three bytes the virtual file system drops from the start of a UTF-8 file.
const utf8ByteOrderMarkLength = 3

// utf16ByteOrderMarkLength is the two bytes the virtual file system drops from the start of a UTF-16 file.
const utf16ByteOrderMarkLength = 2

// isUTF16File reports whether the bytes behind text were UTF-16. The virtual file system returns decoded text only
// (it decodes a UTF-16 byte order mark and drops a UTF-8 one), so the file's byte size tells: UTF-8 is as long as the
// text, or three bytes longer with a byte order mark; UTF-16 is two bytes of mark and two bytes per code unit.
// DEVIATION: a four byte file that is either a UTF-8 mark and one ASCII letter or a UTF-16 mark and one letter reads
// as UTF-8.
func isUTF16File(text string, size int) bool {
	if size == len(text) || size == len(text)+utf8ByteOrderMarkLength {
		return false
	}
	return size == utf16ByteOrderMarkLength+2*jskit.Length(text)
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

// ReadSourceFiles reads every file under root. TypeScript runs the reads concurrently on a worker pool; the result
// order is the order of files. It reads the file system, so it takes the leading fileSystem parameter.
// Synchronous opens are slow on Windows; overlapping them hides most of that latency.
func ReadSourceFiles(fileSystem vfs.FS, root string, files []string) []model.SourceRead {
	entries := make([]model.SourceRead, len(files))
	for index, file := range files {
		filename := platformJoin(root, file)
		info := fileSystem.Stat(filename)
		contents, readable := fileSystem.ReadFile(filename)
		if info == nil || !info.Mode().IsRegular() || !readable {
			entries[index] = model.SourceRead{}
			continue
		}
		size := int(info.Size())
		// ts.sys.readFile owns UTF-16 detection; keep its decoding for those rare files.
		utf16 := isUTF16File(contents, size)
		// The virtual file system has already dropped one byte order mark, which the TypeScript's
		// replace(/^\uFEFF/, '') does too.
		text := decodeUTF8Lossily(contents)
		entries[index] = model.SourceRead{Text: &text, Size: &size, UTF16: utf16}
	}
	return entries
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
	dataAccess, limits := options.DataAccess, options.Limits
	if text == nil {
		panic("Unable to read source: " + file)
	}
	sourceText := *text
	disk := model.DiskFacts{Size: len(sourceText)}
	if options.Disk != nil && options.Disk.Size != nil {
		disk = model.DiskFacts{Size: *options.Disk.Size, UTF16: options.Disk.UTF16}
	}
	filename := platformJoin(root, file)
	source := createSourceFile(filename, sourceText)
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
		return &model.UnparsableSource{
			ParseErrors: parseErrors,
			Usage:       collectModuleUsage(source, file, resolve),
			Facts:       factsOfSource(source, sourceText, disk, options.IndexIdentifiers),
		}, nil
	}
	compilerOptions := optionsOf(resolve, filename)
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
	} else {
		facts = computeFileFacts(fileSystem, source, file, sourceText, disk, options)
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
	findings = append(findings, rootunused.CheckUnusedBindings(source, file, optionsOrEmpty)...)
	findings = append(findings, quality.CheckStrayConsole(fileSystem, source, file, optionsOrEmpty, allowedConsoleMethods, resolve.Resolve)...)
	findings = append(findings, facts.HygieneFindings...)
	findings = append(findings, architecturequalitydata.CheckModernSyntax(source, file, resolve.Resolve)...)
	analyzed := &model.AnalyzedSource{
		Generated:  facts.Generated,
		Bundled:    facts.Bundled,
		Duplicates: facts.Duplicates,
		Findings:   findings,
		Edges:      architecture.CollectEdges(source, file, resolve.Resolve, compilerOptions),
		ConstEnums: facts.ConstEnums,
		Usage:      usage,
		Facts:      withIdentifierIndex(facts.SourceFacts, sourceText, disk, options.IndexIdentifiers),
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
func computeFileFacts(fileSystem vfs.FS, source *ast.SourceFile, file string, text string, disk model.DiskFacts, options model.AnalysisOptions) model.FileFacts {
	limits := options.Limits
	generated := analysis.GeneratedSource(source, file)
	var minimumBodyNodes *int
	var functionLimits *architecturequalitydata.FunctionLimits
	if limits != nil {
		minimumBodyNodes = limits.MinDuplicateNodes
		functionLimits = &architecturequalitydata.FunctionLimits{MaxDepth: limits.MaxDepth, MaxComplexity: limits.MaxComplexity}
	}
	bundled := maintanalysis.IsAttributedBundle(source, file)
	duplicates := analysis.ExtractImplementations(fileSystem, source, file, &generated, minimumBodyNodes)
	functionFindings := architecturequalitydata.AnalyzeFunctions(source, file, functionLimits)
	sizeFindings := []*rule.Finding{}
	sizeFindings = append(sizeFindings, analysis.CheckDeclarativeImports(source, file, options.DeclarativeRules)...)
	sizeFindings = append(sizeFindings, quality.CheckSizeLimits(fileSystem, source, file, limits, &generated)...)
	hygieneFindings := []*rule.Finding{}
	hygieneFindings = append(hygieneFindings, architecturequalitydata.CheckDeprecatedApis(source, file)...)
	hygieneFindings = append(hygieneFindings, quality.CheckTypeSafetyHygiene(fileSystem, source, file)...)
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
