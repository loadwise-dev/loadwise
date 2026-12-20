// Port of lib/performance/project-host.ts.
// The TypeScript compiler host, file probes and config diagnostics a scan builds its programs from.
package perfcore

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/diagnosticwriter"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/locale"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// HostProbes are the file-system probes a scan caches; they replace the compiler host's own. ReadFile reports `ok`
// false for the TypeScript `undefined`.
type HostProbes struct {
	FileExists      func(filename string) bool
	DirectoryExists func(directory string) bool
	ReadFile        func(filename string) (string, bool)
}

// JSDocParsingMode is TypeScript's `ts.JSDocParsingMode`; typescript-go has no such switch, so the value only
// travels from DocMode to CreateSharedLibs.
type JSDocParsingMode int

const (
	JSDocParsingModeParseAll JSDocParsingMode = iota
	JSDocParsingModeParseNone
	JSDocParsingModeParseForTypeErrors
	JSDocParsingModeParseForTypeInfo
)

// bundledLibPattern matches the file name of a bundled compiler lib.
var bundledLibPattern = jsre.MustCompile(`^lib(?:\.[\w.-]+)?\.d\.ts$`, "")

// DocMode is `ts.JSDocParsingMode.ParseForTypeErrors`.
const DocMode = JSDocParsingModeParseForTypeErrors

const (
	noInputsCode        = 18003
	emptyFilesListCode  = 18002
	preReadConcurrency  = 32
	missingTypeLibCode  = 2688
	removedOptionCode   = 5102
	removedOptionValue  = 5108
	nonRelativePathCode = 5090
)

// nonRelativePathsMessage is the TypeScript 6 wording of the check typescript-go reports as nonRelativePathCode.
const nonRelativePathsMessage = "Non-relative paths are not allowed when 'baseUrl' is not set. Did you forget a leading './'?"

// PreReadSourcesOptions is the object parameter of `preReadSources`.
type PreReadSourcesOptions struct {
	// Project is nil when undefined. The TypeScript takes a string or an array; one entry is the `-p` input.
	Project []string
	Files   []string
	// OnlyFiles is nil when undefined.
	OnlyFiles func(filename string) bool
}

// currentDirectory is process.cwd() with forward slashes.
func currentDirectory() string {
	directory, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	return tspath.NormalizeSlashes(directory)
}

// probedFileSystem is the file system with the scan's cached probes in place of its own.
type probedFileSystem struct {
	vfs.FS
	probes HostProbes
}

func (fileSystem *probedFileSystem) FileExists(path string) bool {
	if fileSystem.probes.FileExists != nil {
		return fileSystem.probes.FileExists(path)
	}
	return fileSystem.FS.FileExists(path)
}

func (fileSystem *probedFileSystem) DirectoryExists(path string) bool {
	if fileSystem.probes.DirectoryExists != nil {
		return fileSystem.probes.DirectoryExists(path)
	}
	return fileSystem.FS.DirectoryExists(path)
}

func (fileSystem *probedFileSystem) ReadFile(path string) (string, bool) {
	if fileSystem.probes.ReadFile != nil {
		return fileSystem.probes.ReadFile(path)
	}
	return fileSystem.FS.ReadFile(path)
}

// configHost is the host a config is parsed with.
type configHost struct {
	fileSystem       vfs.FS
	currentDirectory string
}

func (host *configHost) FS() vfs.FS                  { return host.fileSystem }
func (host *configHost) GetCurrentDirectory() string { return host.currentDirectory }

// PreReadSources reads the project's source files concurrently before synchronous program creation so disk IO does
// not serialize across thousands of files. The result maps canonical names to text (nil pointer for undefined).
func PreReadSources(fileSystem vfs.FS, options PreReadSourcesOptions) map[string]*string {
	type candidate struct{ canonical, resolved string }
	candidates := []candidate{}
	seen := map[string]bool{}
	addCandidate := func(filename string) {
		if !coresyntaxast.IsSourceInput(filename) {
			return
		}
		resolved, err := filepath.Abs(filename)
		if err != nil {
			resolved = filepath.Clean(filename)
		}
		// A filtered file can still supply types through the compiler host's on-demand reads.
		if options.OnlyFiles != nil && !options.OnlyFiles(resolved) {
			return
		}
		canonical := CanonicalFileName(resolved)
		if !seen[canonical] {
			seen[canonical] = true
			candidates = append(candidates, candidate{canonical: canonical, resolved: resolved})
		}
	}
	if len(options.Files) > 0 {
		for _, file := range options.Files {
			addCandidate(file)
		}
	} else {
		func() {
			// Invalid or missing configs are surfaced by analyzeSources with its full error context.
			defer func() { _ = recover() }()
			workingDirectory := currentDirectory()
			var entries []coresyntaxast.ScanEntry
			var err error
			if len(options.Project) == 1 {
				entries, err = coresyntaxast.ScanEntries(fileSystem, workingDirectory, &options.Project[0], nil, nil)
			} else {
				entries, err = coresyntaxast.ScanEntries(fileSystem, workingDirectory, nil, options.Project, nil)
			}
			if err != nil {
				return
			}
			host := &configHost{fileSystem: fileSystem, currentDirectory: workingDirectory}
			for _, entry := range entries {
				parsed, _ := tsoptions.GetParsedCommandLineOfConfigFile(entry.Config, &core.CompilerOptions{}, nil, host, nil)
				if parsed == nil {
					continue
				}
				for _, file := range parsed.FileNames() {
					addCandidate(file)
				}
			}
		}()
	}

	result := map[string]*string{}
	var mutex sync.Mutex
	totalCharacters := 0
	index := 0
	worker := func() {
		for {
			mutex.Lock()
			if index >= len(candidates) {
				mutex.Unlock()
				return
			}
			next := candidates[index]
			index++
			full := totalCharacters >= maximumCachedCharacters
			mutex.Unlock()
			if full {
				return
			}
			// Unreadable files fall back to the host's synchronous read.
			text, ok := fileSystem.ReadFile(next.resolved)
			if !ok {
				continue
			}
			length := jskit.Length(text)
			mutex.Lock()
			if totalCharacters+length <= maximumCachedCharacters {
				totalCharacters += length
				result[next.canonical] = &text
			}
			mutex.Unlock()
		}
	}
	var workers sync.WaitGroup
	for range min(preReadConcurrency, len(candidates)) {
		workers.Go(worker)
	}
	workers.Wait()
	return result
}

// projectHost is the compiler host of one program: the compiler's own over the cached probes, with the shared libs and
// the workspace fallback of the scan.
type projectHost struct {
	compiler.CompilerHost
	settings           *core.CompilerOptions
	sharedLibs         *SharedLibs
	workspacePackages  map[string]string
	findWorkspaceEntry WorkspaceEntryFinder
}

func (host *projectHost) GetSourceFile(options ast.SourceFileParseOptions) *ast.SourceFile {
	filename := options.FileName
	if host.sharedLibs == nil {
		return host.CompilerHost.GetSourceFile(options)
	}
	isBundledLib := bundledLibPattern.Test(tspath.GetBaseFileName(filename)) &&
		tspath.GetDirectoryPath(filename) == tspath.RemoveTrailingDirectorySeparator(host.DefaultLibraryPath())
	isPackageDeclaration := strings.HasSuffix(filename, ".d.ts") &&
		(strings.Contains(filename, "/node_modules/") || strings.Contains(filename, "\\node_modules\\"))
	if isBundledLib || isPackageDeclaration {
		host.sharedLibs.mutex.Lock()
		snapshot, known := host.sharedLibs.Snapshots[filename]
		host.sharedLibs.mutex.Unlock()
		if !known {
			if contents, ok := host.FS().ReadFile(filename); ok {
				snapshot, known = contents, true
				host.sharedLibs.mutex.Lock()
				host.sharedLibs.Snapshots[filename] = snapshot
				host.sharedLibs.mutex.Unlock()
			}
		}
		if known {
			// The registry separates ASTs by compiler settings and module format, bounded to the most recent
			// settings keys so large monorepos do not retain every bucket.
			return host.sharedLibs.Acquire(filename, host.settings, snapshot, options)
		}
	}
	return host.CompilerHost.GetSourceFile(options)
}

// ResolveUnresolvedModule is `resolveWorkspaceSources` of workspace-sources.ts, installed when workspace packages
// exist.
func (host *projectHost) ResolveUnresolvedModule(moduleName string, _ string) string {
	if len(host.workspacePackages) == 0 || host.findWorkspaceEntry == nil {
		return ""
	}
	return resolveWorkspaceSources(host.workspacePackages, host.findWorkspaceEntry, moduleName)
}

// CreateHost builds the compiler host of one program; `sharedLibs` and `workspacePackages` are nil when undefined.
func CreateHost(
	fileSystem vfs.FS,
	settings *core.CompilerOptions,
	sharedLibs *SharedLibs,
	probes HostProbes,
	workspacePackages map[string]string,
	findWorkspaceEntry WorkspaceEntryFinder,
) compiler.CompilerHost {
	// host.jsDocParsingMode = docMode has no counterpart: typescript-go parses JSDoc as it needs it.
	probed := &probedFileSystem{FS: fileSystem, probes: probes}
	return &projectHost{
		CompilerHost:       compiler.NewCompilerHost(currentDirectory(), probed, bundled.LibPath(), nil, nil),
		settings:           settings,
		sharedLibs:         sharedLibs,
		workspacePackages:  workspacePackages,
		findWorkspaceEntry: findWorkspaceEntry,
	}
}

// withDiagnosticLocation puts the diagnostic's file, line and column in front of `message`.
func withDiagnosticLocation(diagnostic *ast.Diagnostic, message string) string {
	file := diagnostic.File()
	if file == nil {
		return message
	}
	line, character := tsx.ECMALineAndCharacter(file, diagnostic.Pos())
	return file.FileName() + "(" + strconv.Itoa(line+1) + "," + strconv.Itoa(character+1) + ") " + message
}

// flattenedMessage is `ts.flattenDiagnosticMessageText(diagnostic.messageText, '\n')`.
func flattenedMessage(diagnostic *ast.Diagnostic) string {
	return diagnosticwriter.FlattenDiagnosticMessage(diagnosticwriter.WrapASTDiagnostic(diagnostic), "\n", locale.Default)
}

// DiagnosticText is the diagnostic's message with its location in front.
func DiagnosticText(diagnostic *ast.Diagnostic) string {
	return withDiagnosticLocation(diagnostic, flattenedMessage(diagnostic))
}

// AnalysisOptions: projects written for TypeScript 5 keep options the bundled compiler deprecates; analysis is
// unaffected. Returns a fresh copy of `{ noEmit: true, ignoreDeprecations: '6.0' }`.
func AnalysisOptions() *core.CompilerOptions {
	return &core.CompilerOptions{NoEmit: core.TSTrue, IgnoreDeprecations: "6.0"}
}

// firstQuotedName is `/'([^']+)'/`; the class has no JavaScript-specific meaning in Go's regexp as well.
var firstQuotedName = jsre.MustCompile(`'([^']+)'`, "")

// reportMissingTypeLibraries: every program of a monorepo usually names the same missing libraries, so each distinct
// note prints once.
func reportMissingTypeLibraries(diagnostics []*ast.Diagnostic) {
	names := []string{}
	for _, diagnostic := range diagnostics {
		if match := firstQuotedName.Exec(DiagnosticText(diagnostic)); match != nil {
			if name, found := match.Group(1); found && name != "" {
				names = append(names, name)
			}
		}
	}
	note := "Note: type libraries not installed (" + strings.Join(names, ", ") + "); analysis continued without them."
	noteOnce(note)
}

// ParseProjectConfig parses a tsconfig through the probes; an unrecoverable config diagnostic panics with its text
// (the TypeScript throws).
func ParseProjectConfig(fileSystem vfs.FS, filename string, probes HostProbes) *tsoptions.ParsedCommandLine {
	host := &configHost{fileSystem: &probedFileSystem{FS: fileSystem, probes: probes}, currentDirectory: currentDirectory()}
	configFileName := tspath.GetNormalizedAbsolutePath(filename, host.currentDirectory)
	configText, readable := host.fileSystem.ReadFile(configFileName)
	if !readable {
		// The compiler words the unrecoverable diagnostic of a config it cannot read.
		_, unrecoverable := tsoptions.GetParsedCommandLineOfConfigFile(filename, &core.CompilerOptions{}, nil, host, nil)
		panic(errors.New(DiagnosticText(unrecoverable[0])))
	}
	configPath := tspath.ToPath(configFileName, host.currentDirectory, host.fileSystem.UseCaseSensitiveFileNames())
	extraFileExtensions := make([]tsoptions.FileExtensionInfo, len(sharedmisc.ComponentExtensions))
	for index, extension := range sharedmisc.ComponentExtensions {
		extraFileExtensions[index] = tsoptions.FileExtensionInfo{
			Extension:      extension.Extension,
			IsMixedContent: extension.IsMixedContent,
			ScriptKind:     core.ScriptKind(extension.ScriptKind),
		}
	}
	return tsoptions.ParseJsonSourceFileConfigFileContent(
		tsoptions.NewTsconfigSourceFileFromFilePath(configFileName, configPath, configText),
		host,
		tspath.GetDirectoryPath(configFileName),
		&core.CompilerOptions{},
		nil,
		configFileName,
		nil,
		extraFileExtensions,
		nil,
	)
}

// UninstalledBaseConfigs are the config errors that name an uninstalled `extends` package.
func UninstalledBaseConfigs(parsed *tsoptions.ParsedCommandLine) []*ast.Diagnostic {
	uninstalled := []*ast.Diagnostic{}
	for _, diagnostic := range parsed.Errors {
		if _, found := sharedcore.MissingPackageBase(diagnostic); found {
			uninstalled = append(uninstalled, diagnostic)
		}
	}
	return uninstalled
}

// BlockingConfigErrorOptions is the options object of `blockingConfigErrors`.
type BlockingConfigErrorOptions struct {
	AllowNoSourceFiles bool
	AllowsJs           bool
	Explicit           bool
}

// BlockingConfigErrors are the config errors that stop a scan. A config that lists no inputs is fine when the final
// source count decides it: `checkJs` turns JavaScript on when `allowJs` is unset, and a discovered config that
// leaves the JavaScript out still has that JavaScript checked.
func BlockingConfigErrors(
	parsed *tsoptions.ParsedCommandLine,
	missingBases []*ast.Diagnostic,
	options BlockingConfigErrorOptions,
) []*ast.Diagnostic {
	toleratesNoInputs := options.AllowNoSourceFiles || (!options.AllowsJs && !options.Explicit)
	blocking := []*ast.Diagnostic{}
	for _, diagnostic := range parsed.Errors {
		isMissingBase := false
		for _, missingBase := range missingBases {
			if missingBase == diagnostic {
				isMissingBase = true
				break
			}
		}
		switch {
		case isMissingBase:
		case diagnostic.Code() == noInputsCode:
			if !toleratesNoInputs {
				blocking = append(blocking, diagnostic)
			}
		case diagnostic.Code() == emptyFilesListCode:
			if !options.AllowNoSourceFiles {
				blocking = append(blocking, diagnostic)
			}
		default:
			blocking = append(blocking, diagnostic)
		}
	}
	return blocking
}

// NoteMissingBases: referenced projects usually share their bases, so each missing base is noted once (on stderr).
func NoteMissingBases(
	missingBases []*ast.Diagnostic,
	notedBases *jskit.Set[string],
	parsed *tsoptions.ParsedCommandLine,
	compilerOptions *core.CompilerOptions,
) {
	for _, diagnostic := range missingBases {
		base, found := sharedcore.MissingPackageBase(diagnostic)
		if !found || notedBases.Has(base) {
			continue
		}
		notedBases.Add(base)
		jsxNote := ""
		if compilerOptions != parsed.CompilerOptions() {
			jsxNote = " and JSX enabled"
		}
		writeNote(jskit.TrimEnd("Note: " + DiagnosticText(diagnostic) + " Checked with this config's own settings" + jsxNote +
			" until it is installed. " + sharedcore.GeneratedConfigHint(base, found)))
	}
}
