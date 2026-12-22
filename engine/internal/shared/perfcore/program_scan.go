// Port of lib/performance/program-scan.ts.
// Runs the analyzers over every source file of one TypeScript program.
package perfcore

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/architecturequalitydata"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// pillarAnalyzer is `{ pillar, analyzeFile }` for the analyzer the foundation registered under the pillar name
// (analyzers/perf, rel, a11y). The analyzers work on a `*rule.Context`, so the closure keeps the `*rule.Program` of the
// program it analysed last: one scan analyses a program file after file, and its per-program caches live there. The
// previous program's checker is released when the next program arrives. Each call of PerformanceAnalyzers and the like
// builds its own closures, so no state is shared between scans.
func pillarAnalyzer(pillar model.PillarName) model.SourceAnalyzer {
	var mutex sync.Mutex
	var current *rule.Program
	var release func()
	return model.SourceAnalyzer{
		Pillar: pillar,
		AnalyzeFile: func(program *compiler.Program, sourceFile *ast.SourceFile, policy *rule.Policy) []*rule.Finding {
			analyzer := rule.AnalyzerFor(string(pillar))
			if analyzer == nil {
				panic(errors.New("the " + string(pillar) + " analyzer is not registered"))
			}
			mutex.Lock()
			defer mutex.Unlock()
			if current == nil || current.TS != program {
				if release != nil {
					release()
				}
				var typeChecker *checker.Checker
				typeChecker, release = program.GetTypeChecker(context.Background())
				scan := &rule.Scan{CurrentDirectory: program.GetCurrentDirectory(), FS: program.Host().FS()}
				current = &rule.Program{Scan: scan, TS: program, Checker: typeChecker, Options: program.Options(), FS: program.Host().FS()}
			}
			current.Scan.Policy = policy
			analysis := rule.NewContext(current.Scan, current, sourceFile, string(pillar))
			analyzer.AnalyzeFile(analysis)
			// The analyzers' own sort by line, column and rule id is left out: scanProgram's compareFindings sort is
			// stable and uses the same keys after the file, so equal findings keep the order they were found in.
			return analysis.Findings()
		},
	}
}

// PerformanceAnalyzers is `[{ pillar: 'performance', analyzeFile }]`. Each analyzer is { pillar, analyzeFile(program,
// sourceFile, policy) }. With more than one, every finding is stamped with its pillar (see sourcePillarOf) so the
// caller can split the report. A lone analyzer leaves the split to each finding's rule id. A function so that no
// package-level state exists; it returns a fresh slice.
func PerformanceAnalyzers() []model.SourceAnalyzer {
	return []model.SourceAnalyzer{pillarAnalyzer(model.PillarNamePerformance)}
}

// ReliabilityAnalyzer is the reliability pillar's analyzer.
func ReliabilityAnalyzer() model.SourceAnalyzer {
	return pillarAnalyzer(model.PillarNameReliability)
}

// ReliabilityAnalyzers: reliability needs the performance analyzer too, for the reliability rules it still finds.
func ReliabilityAnalyzers() []model.SourceAnalyzer {
	return append(PerformanceAnalyzers(), ReliabilityAnalyzer())
}

// AccessibilityAnalyzer: nothing of accessibility lives in the performance analyzer, so `loadwise a11y` runs this
// one alone.
func AccessibilityAnalyzer() model.SourceAnalyzer {
	return pillarAnalyzer(model.PillarNameAccessibility)
}

// writeNote is console.error.
// TODO(F-scan-program): Node prints each distinct note once and in job order; the Go engine returns notes in the
// outcome (`rule.Program.Note`). Without a program to hold them they go to stderr directly.
func writeNote(line string) {
	observed.Stderr(line)
}

// noteOnce prints a coverage note. TODO(F-scan-program): Node keeps coverage-notes.ts (`noteOnce` dedupes by key, per
// thread); the Go engine reports the note through the outcome so that Node dedupes it.
func noteOnce(note string) {
	writeNote(note)
}

// isSkippedFileRecorded is `isSkippedFileRecorded` of coverage-notes.ts.
func isSkippedFileRecorded(skippedFiles []model.SkippedFile, skipped model.SkippedFile) bool {
	return slices.Contains(skippedFiles, skipped)
}

// recordSkippedFile: a skipped file is coverage the report lacks, so it is listed once and the run can never look like
// a pass. TODO(F-scan-program): coverage-notes.ts stays in Node.
func recordSkippedFile(skippedFiles *[]model.SkippedFile, skipped model.SkippedFile, note string) {
	if isSkippedFileRecorded(*skippedFiles, skipped) {
		return
	}
	*skippedFiles = append(*skippedFiles, skipped)
	writeNote("Note: " + note)
}

// syntaxFailure is the `SyntaxFailure` of flow-skips.ts.
type syntaxFailure struct {
	code int
	line int
}

// recordUnparsedFile lists a file that does not parse. TODO(F-scan-program): flow-skips.ts stays in Node, which
// classifies Flow-typed and test files by the failures; the engine sends every failure's code, line and reason. Here
// the file is listed and noted as one that is neither.
func recordUnparsedFile(skippedFiles *[]model.SkippedFile, failures []syntaxFailure, describe func(index int) (model.SkippedFile, string)) {
	skipped, note := describe(0)
	recordSkippedFile(skippedFiles, skipped, note)
}

// unparsedFileNote is `unparsedFileNote` of flow-skips.ts.
func unparsedFileNote(file string, reason string) (model.SkippedFile, string) {
	return model.SkippedFile{File: file, Reason: reason}, reason + " Skipped that file, which does not parse."
}

// analyzerRun is the `AnalyzerRun` interface.
type analyzerRun struct {
	program       *compiler.Program
	source        *ast.SourceFile
	file          string
	policy        *rule.Policy
	skippedFiles  *[]model.SkippedFile
	analyzerSkips model.AnalyzerSkips
	analyzers     []model.SourceAnalyzer
}

// failureText is `error instanceof Error ? error.message : String(error)` of a recovered panic.
func failureText(failure any) string {
	if failureError, isError := failure.(error); isError {
		return failureError.Error()
	}
	return fmt.Sprint(failure)
}

// analyzeSource runs one analyzer; a panic is the TypeScript's throw, returned as the failure text.
func analyzeSource(analyzer model.SourceAnalyzer, run analyzerRun) (findings []*rule.Finding, failure *string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if run.skippedFiles == nil {
				panic(recovered)
			}
			text := failureText(recovered)
			findings, failure = nil, &text
		}
	}()
	return analyzer.AnalyzeFile(run.program, run.source, run.policy), nil
}

func runAnalyzers(run analyzerRun) []*rule.Finding {
	findings := []*rule.Finding{}
	directory := run.program.GetCurrentDirectory()
	for _, analyzer := range run.analyzers {
		// One failing analyzer must not hide the findings of the other files or analyzers.
		analyzerFindings, failure := analyzeSource(analyzer, run)
		if failure != nil {
			skipped := model.SkippedFile{File: run.file, Reason: *failure}
			note := "The " + string(analyzer.Pillar) + " analysis of " + run.file + " failed (" + *failure + "). Skipped that file for that analyzer."
			skippedFiles := run.skippedFiles
			if run.analyzerSkips != nil {
				key := string(analyzer.Pillar)
				recorded, found := run.analyzerSkips.Get(key)
				if !found {
					recorded = &[]model.SkippedFile{}
					run.analyzerSkips.Set(key, recorded)
				}
				skippedFiles = recorded
			}
			recordSkippedFile(skippedFiles, skipped, note)
			continue
		}
		for _, finding := range analyzerFindings {
			file := run.source.FileName()
			if known, ok := finding.Get("file"); ok {
				if text, isText := known.(string); isText {
					file = text
				}
			}
			finding.Set("file", system.RelativeToCurrentDirectory(directory, file))
			if related, ok := finding.Get("related"); ok {
				finding.Set("related", relativeRelated(directory, related))
			}
			if len(run.analyzers) > 1 {
				finding.Set("pillar", string(architecturequalitydata.SourcePillarOf(finding.RuleID(), analyzer.Pillar)))
			}
			findings = append(findings, finding)
		}
	}
	return findings
}

// relativeRelated maps the locations of `finding.related`: an absolute `file` becomes relative to the working
// directory, in place (`{ ...location, file }`). Anything else stays as it is.
func relativeRelated(directory string, related any) any {
	moveLocation := func(location *rule.Object) *rule.Object {
		file, ok := location.Get("file")
		if text, isText := file.(string); ok && isText && isAbsolutePath(text) {
			return location.Clone().Set("file", system.RelativeToCurrentDirectory(directory, text))
		}
		return location
	}
	switch locations := related.(type) {
	case []*rule.Object:
		moved := make([]*rule.Object, len(locations))
		for index, location := range locations {
			moved[index] = moveLocation(location)
		}
		return moved
	case []any:
		moved := make([]any, len(locations))
		for index, location := range locations {
			if object, isObject := location.(*rule.Object); isObject {
				moved[index] = moveLocation(object)
			} else {
				moved[index] = location
			}
		}
		return moved
	}
	return related
}

// AnalyzeProgram runs ScanProgram inside the source scan inventories. Fatal option errors and unparsable files
// without a skip list panic with the TypeScript's error text.
func AnalyzeProgram(options model.ProgramScanOptions) model.ScanResult {
	return WithSourceScanInventories(func() model.ScanResult { return ScanProgram(options) })
}

// optionErrorText is DiagnosticText for an option error. The TypeScript engine builds its programs from settings
// without the config's syntax tree, so its option errors carry no location; typescript-go places them in the config.
func optionErrorText(diagnostic *ast.Diagnostic) string {
	if diagnostic.Code() == nonRelativePathCode {
		return nonRelativePathsMessage
	}
	return flattenedMessage(diagnostic)
}

// checkOptions is the head of scanProgram: `program.getOptionsDiagnostics()`. A fatal option error stops the program,
// and type libraries that are not installed are noted once. Option errors typescript-go reports only because
// TypeScript 7 removed the option (baseUrl, node10, ES5, ...) never stop a scan of the TypeScript engine, which silences
// their deprecation.
func checkOptions(program *compiler.Program) {
	missingLibraries := []*ast.Diagnostic{}
	fatalErrors := []string{}
	for _, diagnostic := range program.GetProgramDiagnostics() {
		switch diagnostic.Code() {
		case missingTypeLibCode:
			missingLibraries = append(missingLibraries, diagnostic)
		case removedOptionCode, removedOptionValue:
		default:
			fatalErrors = append(fatalErrors, optionErrorText(diagnostic))
		}
	}
	if len(fatalErrors) > 0 {
		panic(errors.New(strings.Join(fatalErrors, "\n")))
	}
	if len(missingLibraries) > 0 {
		// sortAndDeduplicateDiagnostics orders diagnostics without a file by their message text.
		jskit.SortStable(missingLibraries, func(left *ast.Diagnostic, right *ast.Diagnostic) int {
			return jskit.CompareStrings(flattenedMessage(left), flattenedMessage(right))
		})
		missingLibraries = slices.CompactFunc(missingLibraries, func(left *ast.Diagnostic, right *ast.Diagnostic) bool {
			return flattenedMessage(left) == flattenedMessage(right)
		})
		reportMissingTypeLibraries(missingLibraries)
	}
}

// ScanProgram runs the analyzers over every input of one program.
func ScanProgram(options model.ProgramScanOptions) model.ScanResult {
	program := options.Program
	inputs := options.Inputs
	if inputs == nil {
		inputs = program.CommandLine().FileNames()
	}
	scanned := options.Scanned
	if scanned == nil {
		scanned = jskit.NewSet[string]()
	}
	unresolvedPackages := options.UnresolvedPackages
	if unresolvedPackages == nil {
		unresolvedPackages = jskit.NewSet[string]()
	}
	analyzers := options.Analyzers
	if analyzers == nil {
		analyzers = PerformanceAnalyzers()
	}
	checkOptions(program)
	findings := []*rule.Finding{}
	localFiles := map[*ast.SourceFile]bool{}
	directory := program.GetCurrentDirectory()
	fileSystem := program.Host().FS()
	for _, filename := range inputs {
		if !coresyntaxast.IsSourceInput(filename) {
			continue
		}
		source := program.GetSourceFile(filename)
		if source == nil {
			panic(errors.New("Unable to load source: " + filename))
		}
		if localFiles[source] {
			continue
		}
		recordingSkips := options.SkippedFiles
		if recordingSkips == nil {
			recordingSkips = options.AnalyzerFailures
		}
		analyze := func(file string) []*rule.Finding {
			return runAnalyzers(analyzerRun{
				program:       program,
				source:        source,
				file:          file,
				policy:        options.Policy,
				skippedFiles:  recordingSkips,
				analyzerSkips: options.AnalyzerSkips,
				analyzers:     analyzers,
			})
		}
		componentScan := perfmisc.ComponentScriptScan{Program: program, Source: source, SkippedFiles: options.SkippedFiles, UnresolvedPackages: unresolvedPackages}
		if perfmisc.AddComponentScriptFindings(&findings, componentScan, analyze) {
			continue
		}
		text := source.Text()
		syntaxErrors := coresyntaxast.RemainingSyntaxFailures(fileSystem, source.FileName(), program.GetSyntacticDiagnostics(context.Background(), source), coresyntaxast.LocateDiagnostic, &text)
		file := system.RelativeToCurrentDirectory(directory, source.FileName())
		// Without a list to record skips in (watch mode), invalid input still surfaces as an error.
		if len(syntaxErrors) > 0 {
			describe := func(syntaxError *ast.Diagnostic) string {
				return withDiagnosticLocation(syntaxError, coresyntaxast.SyntaxFailureMessage(source, syntaxError, nil))
			}
			if options.SkippedFiles == nil {
				described := make([]string, len(syntaxErrors))
				for index, syntaxError := range syntaxErrors {
					described[index] = describe(syntaxError)
				}
				panic(errors.New(strings.Join(described, "\n")))
			}
			failures := make([]syntaxFailure, len(syntaxErrors))
			for index, syntaxError := range syntaxErrors {
				failures[index] = syntaxFailure{code: int(syntaxError.Code()), line: tsx.ECMALine(source, syntaxError.Pos())}
			}
			recordUnparsedFile(options.SkippedFiles, failures, func(index int) (model.SkippedFile, string) {
				return unparsedFileNote(file, describe(syntaxErrors[index]))
			})
			continue
		}
		perfanalysis.CollectUnresolvedPackages(program, source, unresolvedPackages)
		for _, finding := range analyze(file) {
			findings = append(findings, sharedmisc.ToComponentFinding(finding, source.FileName()))
		}
		// Symlinked entry paths can resolve their relative imports differently.
		resolved := tspath.ResolvePath(directory, source.FileName())
		scanned.Add(CanonicalFileName(filepath.FromSlash(resolved)))
		localFiles[source] = true
	}
	jskit.SortStable(findings, coresyntaxast.CompareFindings)
	return model.ScanResult{ScannedFiles: scanned.Len(), Findings: findings}
}
