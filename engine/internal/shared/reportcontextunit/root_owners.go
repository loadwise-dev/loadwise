// Port of lib/performance/analysis/root-owners.ts.
package reportcontextunit

import (
	"runtime"
	"strings"
	"sync"

	"github.com/go-json-experiment/json/jsontext"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/json"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/module"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// OwnedEntry is one scanned config with the root files it lists and, when known, the options its program is built
// with. An empty Scope is the missing scope; nil Options is undefined.
type OwnedEntry struct {
	Config        string
	Scope         string
	ExcludedRoots *jskit.Set[string]
	FileNames     []string
	Options       *core.CompilerOptions
}

// ParsedCommandLine is the part of the compiler's ParsedCommandLine that entryRootOwners reads.
type ParsedCommandLine struct {
	FileNames         []string
	Options           *core.CompilerOptions
	ProjectReferences []string
}

// ChangesGlobals reports whether a root file can change what other files of its program see: global declarations,
// augmentations.
type ChangesGlobals func(file string) bool

// BareImports lists the module names a root imports other than by a relative or absolute path.
type BareImports func(file string) []string

// A triple-slash reference, a global or module augmentation, a side-effect import of code (how packages such as test
// setups add globals; a stylesheet adds none) or a script without imports or exports declares something every file of
// the program sees.
var globalDeclaration = jsre.MustCompile(
	`^[^\S\n]*\/\/\/\s*<reference\b|\bdeclare\s+(?:global|module|namespace)\b|^[^\S\n]*import\s*['"](?![^'"]*\.(?:css|scss|sass|less|styl|pcss)['"])`,
	"m",
)
var moduleSyntax = jsre.MustCompile(`^[^\S\n]*(?:import|export)\b`, "m")

// A JavaScript file that requires or exports through CommonJS is a module too, such as a `jest.config.js`.
var commonJsSyntax = jsre.MustCompile(`\brequire\s*\(|\bmodule\.exports\b|\bexports\.[\w$]+\s*=`, "")
var javaScriptFile = jsre.MustCompile(`\.[cm]?jsx?$`, "i")

// These extensions always make a module, whatever the file contains.
var moduleFile = jsre.MustCompile(`\.[cm][jt]s$`, "i")
var importedModule = jsre.MustCompile(`(?:\bfrom\s*|\bimport\s*(?:\(\s*)?|\brequire\s*\(\s*)['"]([^'"\n]+)['"]`, "g")

func isModuleText(file string, text string) bool {
	return moduleFile.Test(file) || moduleSyntax.Test(text) || (javaScriptFile.Test(file) && commonJsSyntax.Test(text))
}

// globalsReader reads a root's text to tell whether it changes the globals of its program; an unreadable root counts
// as one.
func globalsReader(readFile func(file string) (string, bool)) ChangesGlobals {
	return func(file string) bool {
		text, ok := readFile(file)
		return !ok || globalDeclaration.Test(text) || !isModuleText(file, text)
	}
}

// isAbsolutePath is path.isAbsolute of node:path: on Windows a leading separator or a drive letter followed by one
// (a URL such as `https://x` or a bare `c:` is not absolute), elsewhere a leading slash.
func isAbsolutePath(specifier string) bool {
	if strings.HasPrefix(specifier, "/") {
		return true
	}
	if runtime.GOOS != "windows" {
		return false
	}
	if strings.HasPrefix(specifier, "\\") {
		return true
	}
	if len(specifier) < 3 || specifier[1] != ':' || (specifier[2] != '/' && specifier[2] != '\\') {
		return false
	}
	letter := specifier[0]
	return letter >= 'a' && letter <= 'z' || letter >= 'A' && letter <= 'Z'
}

func bareImportsReader(readFile func(file string) (string, bool)) BareImports {
	return func(file string) []string {
		text, _ := readFile(file)
		var bare []string
		for _, match := range importedModule.All(text) {
			specifier, _ := match.Group(1)
			if !strings.HasPrefix(specifier, ".") && !isAbsolutePath(specifier) {
				bare = append(bare, specifier)
			}
		}
		return bare
	}
}

// Options that only locate the config itself; the rest decides how a shared file type-checks.
var configLocationOptions = []string{"configFile", "configFilePath"}

// Options that hold absolute paths of each package's own folder. Their signature compares what they resolve to instead.
var moduleMappingOptions = []string{"paths", "pathsBasePath", "baseUrl"}
var typePackageOptions = []string{"types", "typeRoots"}

// The file TypeScript resolves automatic type packages from, in the config's folder.
const inferredTypesFile = "__inferred type names__.ts"

// resolutionHost is `ts.sys` for the module resolver: the file system and the working directory of the process.
type resolutionHost struct {
	fileSystem       vfs.FS
	currentDirectory string
}

func (host resolutionHost) FS() vfs.FS                  { return host.fileSystem }
func (host resolutionHost) GetCurrentDirectory() string { return host.currentDirectory }

func configFolder(host resolutionHost, options *core.CompilerOptions) string {
	if options.ConfigFilePath != "" {
		return tspath.GetDirectoryPath(options.ConfigFilePath)
	}
	return host.currentDirectory
}

// The type packages a program loads, by the declaration file each resolves to. Each package folder of a pnpm workspace
// has its own `node_modules/@types`, but they link to the same installed files when the versions match.
func typePackageFiles(host resolutionHost, options *core.CompilerOptions) []string {
	names := options.Types
	if names == nil {
		typeRoots, _ := options.GetEffectiveTypeRoots(host.currentDirectory)
		for _, typeRoot := range typeRoots {
			names = append(names, host.fileSystem.GetAccessibleEntries(typeRoot).Directories...)
		}
	}
	containingFile := tspath.CombinePaths(configFolder(host, options), inferredTypesFile)
	resolver := module.NewResolver(host, options, "", "")
	files := make([]string, 0, len(names))
	for _, name := range names {
		resolved, _ := resolver.ResolveTypeReferenceDirective(name, containingFile, core.ResolutionModeNone, nil)
		if resolved != nil && resolved.IsResolved() {
			files = append(files, resolved.ResolvedFileName)
		} else {
			files = append(files, name)
		}
	}
	jskit.SortStrings(files)
	return files
}

// Loadwise never emits, so these options only add emit-time checks (a file outside `rootDir`, declaration output
// without `declaration`, ...) that would stop a scan. None of them changes the types the rules read.
var emitOnlyOptions = []string{
	"rootDir",
	"outDir",
	"outFile",
	"declaration",
	"declarationDir",
	"declarationMap",
	"emitDeclarationOnly",
	"isolatedDeclarations",
	"composite",
	"incremental",
	"tsBuildInfoFile",
	"sourceMap",
	"inlineSourceMap",
	"inlineSources",
	"sourceRoot",
	"mapRoot",
	"noEmitOnError",
}

// TypeScript 6 removed these TypeScript 5 options and stops the whole program over them, even under
// `ignoreDeprecations`. They only silence errors or shape emit, so dropping them leaves the types the rules read
// unchanged. `keyofStringsOnly` stays: it changes the type of `keyof`.
var removedOptionsWithoutEffect = []string{
	"importsNotUsedAsValues",
	"preserveValueImports",
	"suppressImplicitAnyIndexErrors",
	"suppressExcessPropertyErrors",
	"noStrictGenericChecks",
	"noImplicitUseStrict",
	"charset",
	"out",
}

// optionEntries is `Object.entries(withoutEmitOptions(options))` minus `omitted`, as the option's JSON name and JSON
// value; the options are read through their JSON form, whose keys are the property names of the TypeScript options.
// TODO(F-scan-program): withoutEmitOptions of lib/performance/cli/emit-options.ts stays in Node; the lists above
// repeat its two name lists.
func optionEntries(options *core.CompilerOptions, omitted ...[]string) map[string]jsontext.Value {
	encoded, err := json.Marshal(options)
	if err != nil {
		panic(err)
	}
	entries := map[string]jsontext.Value{}
	if err := json.Unmarshal(encoded, &entries); err != nil {
		panic(err)
	}
	for _, names := range append([][]string{emitOnlyOptions, removedOptionsWithoutEffect}, omitted...) {
		for _, name := range names {
			delete(entries, name)
		}
	}
	return entries
}

func environmentSignature(host resolutionHost, options *core.CompilerOptions) string {
	typing := optionEntries(options, configLocationOptions, moduleMappingOptions, typePackageOptions)
	names := make([]string, 0, len(typing))
	for name := range typing {
		names = append(names, name)
	}
	jskit.SortStrings(names)
	var signature strings.Builder
	signature.WriteString("[[")
	for index, name := range names {
		if index > 0 {
			signature.WriteString(",")
		}
		signature.WriteString("[" + jskit.JSONStringify(name) + "," + string(typing[name]) + "]")
	}
	signature.WriteString("],")
	files, err := json.Marshal(typePackageFiles(host, options))
	if err != nil {
		panic(err)
	}
	signature.Write(files)
	signature.WriteString("]")
	return signature.String()
}

func moduleMapping(options *core.CompilerOptions) string {
	var mapping any
	if options.Paths != nil {
		mapping = []any{options.PathsBasePath, options.Paths}
	}
	encoded, err := json.Marshal([]any{options.BaseUrl, mapping})
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func mapsSpecifier(options *core.CompilerOptions, specifier string) bool {
	if options.Paths == nil {
		return false
	}
	for pattern := range options.Paths.Keys() {
		star := strings.Index(pattern, "*")
		if star < 0 {
			if pattern == specifier {
				return true
			}
			continue
		}
		if strings.HasPrefix(specifier, pattern[:star]) && strings.HasSuffix(specifier, pattern[star+1:]) {
			return true
		}
	}
	return false
}

// ModuleResolver resolves a module name the way one config's program does, from the file that imports it. The empty
// string is the TS `undefined` (nothing resolved).
type ModuleResolver func(specifier string, file string) string

func moduleResolver(host resolutionHost, options *core.CompilerOptions) ModuleResolver {
	resolver := module.NewResolver(host, options, "", "")
	return func(specifier string, file string) string {
		resolved, _ := resolver.ResolveModuleName(specifier, file, core.ResolutionModeNone, nil)
		if resolved == nil {
			return ""
		}
		return resolved.ResolvedFileName
	}
}

// AnalyzesRoot reports whether `config` analyzes `file`, given as the same paths the scan uses.
type AnalyzesRoot func(config string, file string) bool

func analyzesEveryRoot(config string, file string) bool { return true }

type rootOwner struct {
	config string
	depth  int
}

// RootOwners is rootOwners(entries, canonical, changesGlobals, bareImports). A nil changesGlobals is the TS default
// `() => false`, a nil bareImports `() => []`. fileSystem and currentDirectory stand for `ts.sys` and `process.cwd()`.
//
// Monorepo packages often list a sibling package's sources as their own roots (`"include": ["src",
// "../core/src"]`) so their program type-checks against them. Analyzing those roots again in every
// including program grew a scan with packages times shared files, past 30 minutes on large workspaces. The
// config whose own folder holds a root analyzes it; the others still load it for types. A root no
// config's folder holds is still analyzed by every config that lists it. So is a root whose including program types
// it differently from its owner's (other options, `@types`, module mappings or global declarations), as its findings can
// differ.
func RootOwners(
	fileSystem vfs.FS,
	currentDirectory string,
	entries []OwnedEntry,
	canonical func(file string) string,
	changesGlobals ChangesGlobals,
	bareImports BareImports,
) AnalyzesRoot {
	if changesGlobals == nil {
		changesGlobals = func(file string) bool { return false }
	}
	if bareImports == nil {
		bareImports = func(file string) []string { return nil }
	}
	owners := map[string]rootOwner{}
	byConfig := map[string]OwnedEntry{}
	for _, entry := range entries {
		scope := entry.Scope
		if scope == "" {
			scope = tspath.GetDirectoryPath(entry.Config)
		}
		folder := tspath.GetNormalizedAbsolutePath(scope, currentDirectory)
		config := canonical(entry.Config)
		byConfig[config] = entry
		for _, file := range entry.FileNames {
			if !system.IsPathInsideOrEqual(folder, file) || (entry.ExcludedRoots != nil && entry.ExcludedRoots.Has(system.FileKey(file))) {
				continue
			}
			key := canonical(file)
			owner, found := owners[key]
			// The innermost folder owns the root; between configs of one folder the first one does, as a
			// companion jsconfig only adds what its tsconfig left out.
			if !found || len(folder) > owner.depth {
				owners[key] = rootOwner{config: config, depth: len(folder)}
			}
		}
	}
	if len(owners) == 0 {
		return analyzesEveryRoot
	}
	sharesEnvironment := environmentComparer(resolutionHost{fileSystem, currentDirectory}, byConfig, canonical, changesGlobals, bareImports)
	return func(config string, file string) bool {
		owner, found := owners[canonical(file)]
		return !found || owner.config == canonical(config) || !sharesEnvironment(owner.config, canonical(config))
	}
}

type optionalString struct {
	value string
	set   bool
}

// environmentComparer reports whether two configs type a file they share alike: the same type-relevant options and
// type packages, the same modules for the names their shared roots import, and no root that only one of them lists
// declares globals.
func environmentComparer(
	host resolutionHost,
	byConfig map[string]OwnedEntry,
	canonical func(file string) string,
	changesGlobals ChangesGlobals,
	bareImports BareImports,
) func(left string, right string) bool {
	signatures := map[string]optionalString{}
	rootSets := map[string]map[string]bool{}
	resolvers := map[string]ModuleResolver{}
	verdicts := map[string]bool{}
	// The memo maps are filled lazily; the lock keeps a comparer shared by goroutines safe.
	var lock sync.Mutex
	signatureOf := func(config string) optionalString {
		signature, found := signatures[config]
		if !found {
			if options := byConfig[config].Options; options != nil {
				signature = optionalString{environmentSignature(host, options), true}
			}
			signatures[config] = signature
		}
		return signature
	}
	rootsOf := func(config string) map[string]bool {
		roots, found := rootSets[config]
		if !found {
			roots = map[string]bool{}
			for _, file := range byConfig[config].FileNames {
				roots[canonical(file)] = true
			}
			rootSets[config] = roots
		}
		return roots
	}
	addsGlobals := func(config string, other string) bool {
		for _, file := range byConfig[config].FileNames {
			if !rootsOf(other)[canonical(file)] && changesGlobals(file) {
				return true
			}
		}
		return false
	}
	resolverOf := func(config string, options *core.CompilerOptions) ModuleResolver {
		resolver, found := resolvers[config]
		if !found {
			resolver = moduleResolver(host, options)
			resolvers[config] = resolver
		}
		return resolver
	}
	// Mappings written from each package's own folder can still send every name the shared roots import to the same
	// module. Only a name one of them maps, or any name under different base URLs, can resolve differently.
	resolvesAlike := func(left string, right string) bool {
		leftOptions := byConfig[left].Options
		rightOptions := byConfig[right].Options
		if leftOptions == nil || rightOptions == nil || moduleMapping(leftOptions) == moduleMapping(rightOptions) {
			return true
		}
		anyName := leftOptions.BaseUrl != rightOptions.BaseUrl
		rightRoots := rootsOf(right)
		for _, file := range byConfig[left].FileNames {
			if !rightRoots[canonical(file)] {
				continue
			}
			for _, specifier := range bareImports(file) {
				if !anyName && !mapsSpecifier(leftOptions, specifier) && !mapsSpecifier(rightOptions, specifier) {
					continue
				}
				leftModule := resolverOf(left, leftOptions)(specifier, file)
				if leftModule != resolverOf(right, rightOptions)(specifier, file) {
					return false
				}
			}
		}
		return true
	}
	return func(left string, right string) bool {
		lock.Lock()
		defer lock.Unlock()
		key := left + "\x00" + right
		verdict, found := verdicts[key]
		if !found {
			verdict = signatureOf(left) == signatureOf(right) &&
				!addsGlobals(left, right) &&
				!addsGlobals(right, left) &&
				resolvesAlike(left, right)
			verdicts[key] = verdict
		}
		return verdict
	}
}

// EntryRootOwners is entryRootOwners(entries, parse, canonical, readFile). parse returns an error where the TS throws
// and a nil result where it returns undefined; readFile returns false where the TS returns undefined.
//
// Project references visit a config under the scope of the entry that references it, so a scan with
// references keeps analyzing every root. A config that does not parse keeps them too; its visit reports why.
func EntryRootOwners(
	fileSystem vfs.FS,
	currentDirectory string,
	entries []model.ScanEntry,
	parse func(config string) (*ParsedCommandLine, error),
	canonical func(file string) string,
	readFile func(file string) (string, bool),
) AnalyzesRoot {
	if len(entries) < 2 {
		return analyzesEveryRoot
	}
	owned := make([]OwnedEntry, 0, len(entries))
	for _, entry := range entries {
		parsed, err := parse(entry.Config)
		if err != nil {
			return analyzesEveryRoot
		}
		if parsed == nil || len(parsed.ProjectReferences) > 0 {
			return analyzesEveryRoot
		}
		owned = append(owned, OwnedEntry{
			Config:        entry.Config,
			Scope:         entry.Scope,
			ExcludedRoots: entry.ExcludedRoots,
			FileNames:     parsed.FileNames,
			Options:       parsed.Options,
		})
	}
	return RootOwners(fileSystem, currentDirectory, owned, canonical, globalsReader(readFile), bareImportsReader(readFile))
}
