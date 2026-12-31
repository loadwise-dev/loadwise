package engine

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/diagnosticwriter"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/locale"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The option diagnostics of a program scan: their text and locations, the note for missing type libraries and the
// dropping of emit options.

// A `types` entry that is not installed leaves only those globals unresolved.
const missingTypeLibraryCode = 2688

const missingFileCode = 6053

// Option errors typescript-go reports only because TypeScript 7 removed the option (baseUrl, node10, ES5, ...).
// TypeScript 6 deprecates these and the planner silences the deprecation (`ignoreDeprecations: '6.0'`), so they never
// stop a scan of the TypeScript engine.
const (
	removedOptionCode      = 5102
	removedOptionValueCode = 5108
)

// bundlerModuleCode says that `bundler` resolution does not go with the module kind.
const bundlerModuleCode = 5095

// The same check under its TypeScript 6 wording, which is the wording the TypeScript engine stops a scan with.
const (
	nonRelativePathsCode    = 5090
	nonRelativePathsMessage = "Non-relative paths are not allowed when 'baseUrl' is not set. Did you forget a leading './'?"
)

var firstQuotedName = regexp.MustCompile(`'([^']+)'`)

// withoutEmitOptions drops the options that only add emit-time checks, as the planner does before it builds a
// program: Loadwise never emits, and none of them changes the types the rules read.
func withoutEmitOptions(options *core.CompilerOptions) {
	options.RootDir = ""
	options.OutDir = ""
	options.OutFile = ""
	options.Declaration = core.TSUnknown
	options.DeclarationDir = ""
	options.DeclarationMap = core.TSUnknown
	options.EmitDeclarationOnly = core.TSUnknown
	options.IsolatedDeclarations = core.TSUnknown
	options.Composite = core.TSUnknown
	options.Incremental = core.TSUnknown
	options.TsBuildInfoFile = ""
	options.SourceMap = core.TSUnknown
	options.InlineSourceMap = core.TSUnknown
	options.InlineSources = core.TSUnknown
	options.SourceRoot = ""
	options.MapRoot = ""
	options.NoEmitOnError = core.TSUnknown
}

// withoutBaseUrl exists because typescript-go no longer resolves through `baseUrl`, so the option becomes the `paths`
// entries TypeScript 6 resolves it as. A pattern of the config replaces the catch-all, and a pattern that matches never
// falls back to it, as in TypeScript 6.
func (host *programHost) withoutBaseUrl(options *core.CompilerOptions) {
	host.configuredPaths = options.Paths
	baseURL := options.BaseUrl
	if baseURL == "" {
		return
	}
	fromBaseURL := func(target string) string {
		return tspath.ResolvePath(baseURL, target)
	}
	paths := collections.NewOrderedMapWithSizeHint[string, []string](options.Paths.Size() + 1)
	paths.Set("*", []string{fromBaseURL("*")})
	for pattern, targets := range options.Paths.Entries() {
		resolved := make([]string, len(targets))
		for index, target := range targets {
			resolved[index] = fromBaseURL(target)
		}
		paths.Set(pattern, resolved)
	}
	options.Paths = paths
	options.BaseUrl = ""
}

// flattenedMessage is ts.flattenDiagnosticMessageText(diagnostic.messageText, '\n').
func flattenedMessage(diagnostic *ast.Diagnostic) string {
	return diagnosticwriter.FlattenDiagnosticMessage(diagnosticwriter.WrapASTDiagnostic(diagnostic), "\n", locale.Default)
}

func withDiagnosticLocation(diagnostic *ast.Diagnostic, message string) string {
	file := diagnostic.File()
	if file == nil {
		return message
	}
	line, character := tsx.ECMALineAndCharacter(file, diagnostic.Pos())
	return file.FileName() + "(" + strconv.Itoa(line+1) + "," + strconv.Itoa(character+1) + ") " + message
}

// optionErrorText is diagnosticText for an option error. The TypeScript engine builds its programs from settings
// without the config's syntax tree, so its option errors carry no location; typescript-go places them in the config.
func optionErrorText(diagnostic *ast.Diagnostic) string {
	if diagnostic.Code() == nonRelativePathsCode {
		return nonRelativePathsMessage
	}
	return flattenedMessage(diagnostic)
}

// invalidConfigError is an error in the compiler options the project chose.
type invalidConfigError struct{ error }

// bundlerIsOnlyTheFallback tells whether typescript-go, not the project, chose `bundler` resolution. It resolves the
// module kinds TypeScript 7 removed (amd, umd, system) that way, and then rejects its own combination.
func bundlerIsOnlyTheFallback(options *core.CompilerOptions) bool {
	return options.ModuleResolution != core.ModuleResolutionKindBundler
}

// checkOptions is the head of scanProgram: a fatal option error stops the program, and type libraries that are not
// installed are noted once, keyed by the note so it prints once across programs.
func checkOptions(program *rule.Program, skipped []protocol.SkippedFile) error {
	var missingLibraries, fatalErrors []string
	for _, diagnostic := range program.TS.GetProgramDiagnostics() {
		switch diagnostic.Code() {
		case missingTypeLibraryCode:
			missingLibraries = append(missingLibraries, flattenedMessage(diagnostic))
		case removedOptionCode, removedOptionValueCode:
		default:
			// A missing root already recorded by programInputs is a coverage
			// gap. Other missing files (e.g. project references) remain fatal.
			if args := diagnostic.MessageArgs(); diagnostic.Code() == missingFileCode && len(args) > 0 &&
				slices.ContainsFunc(skipped, func(input protocol.SkippedFile) bool {
					return tspath.NormalizePath(input.File) == tspath.NormalizePath(args[0])
				}) {
				continue
			}
			if diagnostic.Code() == bundlerModuleCode && bundlerIsOnlyTheFallback(program.TS.Options()) {
				continue
			}
			fatalErrors = append(fatalErrors, optionErrorText(diagnostic))
		}
	}
	if len(fatalErrors) > 0 {
		return invalidConfigError{errors.New(strings.Join(fatalErrors, "\n"))}
	}
	if len(missingLibraries) == 0 {
		return nil
	}
	// sortAndDeduplicateDiagnostics orders diagnostics without a file by their message text.
	jskit.SortStrings(missingLibraries)
	missingLibraries = slices.Compact(missingLibraries)
	names := make([]string, 0, len(missingLibraries))
	for _, text := range missingLibraries {
		if match := firstQuotedName.FindStringSubmatch(text); match != nil {
			names = append(names, match[1])
		}
	}
	// reportMissingTypeLibraries prints the note once per set of missing libraries (noteOnce(note, note)), so every
	// program of a monorepo that names the same ones prints it once.
	note := "Note: type libraries not installed (" + strings.Join(names, ", ") + "); analysis continued without them."
	program.NoteOnce(note, note)
	return nil
}
