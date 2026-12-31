package rootowners

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

var (
	// Options that only locate the config itself; the rest decides how a shared file type-checks.
	configLocationOptions = []string{"configFile", "configFilePath"}
	// Options that hold absolute paths of each package's own folder. Their signature compares what they resolve to
	// instead.
	moduleMappingOptions = []string{"paths", "pathsBasePath", "baseUrl"}
	typePackageOptions   = []string{"types", "typeRoots"}
)

// inferredTypesFile is the file TypeScript resolves automatic type packages from, in the config's folder.
const inferredTypesFile = "__inferred type names__.ts"

// environmentComparer tells whether two configs, by canonical name, type a file they share alike: the same
// type-relevant options and type packages, the same modules for the names their shared roots import, and no root that
// only one of them lists declares globals. It is not safe for concurrent use.
type environmentComparer struct {
	byConfig   map[string]*ownedEntry
	sources    *sources
	resolution *resolutionHost
	signatures map[string]string
	rootSets   map[string]map[string]bool
	resolvers  map[string]*moduleResolver
	verdicts   map[[2]string]bool
}

func newEnvironmentComparer(byConfig map[string]*ownedEntry, sources *sources) *environmentComparer {
	return &environmentComparer{
		byConfig:   byConfig,
		sources:    sources,
		resolution: newResolutionHost(),
		signatures: map[string]string{},
		rootSets:   map[string]map[string]bool{},
		resolvers:  map[string]*moduleResolver{},
		verdicts:   map[[2]string]bool{},
	}
}

func (c *environmentComparer) sharesEnvironment(left, right string) bool {
	key := [2]string{left, right}
	verdict, found := c.verdicts[key]
	if !found {
		verdict = c.signatureOf(left) == c.signatureOf(right) &&
			!c.addsGlobals(left, right) &&
			!c.addsGlobals(right, left) &&
			c.resolvesAlike(left, right)
		c.verdicts[key] = verdict
	}
	return verdict
}

// signatureOf is environmentSignature of the config's options; configs never compared stay unsigned.
func (c *environmentComparer) signatureOf(config string) string {
	signature, found := c.signatures[config]
	if !found {
		if entry := c.byConfig[config]; entry != nil && entry.options != nil {
			signature = environmentSignature(c.resolution, entry.options)
		}
		c.signatures[config] = signature
	}
	return signature
}

func (c *environmentComparer) rootsOf(config string) map[string]bool {
	roots, found := c.rootSets[config]
	if !found {
		roots = map[string]bool{}
		if entry := c.byConfig[config]; entry != nil {
			for _, file := range entry.fileNames {
				roots[canonical(file)] = true
			}
		}
		c.rootSets[config] = roots
	}
	return roots
}

func (c *environmentComparer) fileNamesOf(config string) []string {
	if entry := c.byConfig[config]; entry != nil {
		return entry.fileNames
	}
	return nil
}

func (c *environmentComparer) addsGlobals(config, other string) bool {
	otherRoots := c.rootsOf(other)
	for _, file := range c.fileNamesOf(config) {
		if !otherRoots[canonical(file)] && c.sources.changesGlobals(file) {
			return true
		}
	}
	return false
}

func (c *environmentComparer) resolverOf(config string, options *tsconfig.Object) *moduleResolver {
	resolver, found := c.resolvers[config]
	if !found {
		resolver = newModuleResolver(c.resolution, options)
		c.resolvers[config] = resolver
	}
	return resolver
}

// resolvesAlike: mappings written from each package's own folder can still send every name the shared roots import to
// the same module. Only a name one of them maps, or any name under different base URLs, can resolve differently.
func (c *environmentComparer) resolvesAlike(left, right string) bool {
	leftEntry, rightEntry := c.byConfig[left], c.byConfig[right]
	if leftEntry == nil || rightEntry == nil || leftEntry.options == nil || rightEntry.options == nil {
		return true
	}
	leftOptions, rightOptions := leftEntry.options, rightEntry.options
	if moduleMapping(leftOptions) == moduleMapping(rightOptions) {
		return true
	}
	anyName := !strictEqual(option(leftOptions, "baseUrl"), option(rightOptions, "baseUrl"))
	rightRoots := c.rootsOf(right)
	for _, file := range leftEntry.fileNames {
		if !rightRoots[canonical(file)] {
			continue
		}
		for _, specifier := range c.sources.bareImports(file) {
			if !anyName && !mapsSpecifier(leftOptions, specifier) && !mapsSpecifier(rightOptions, specifier) {
				continue
			}
			leftModule := c.resolverOf(left, leftOptions).resolve(specifier, file)
			if leftModule != c.resolverOf(right, rightOptions).resolve(specifier, file) {
				return false
			}
		}
	}
	return true
}

// environmentSignature is JSON.stringify([Object.entries(typing).sort(by localeCompare of the names),
// typePackageFiles(options)]) where typing is withoutEmitOptions(options) without the location, mapping and type
// package options.
func environmentSignature(host *resolutionHost, options *tsconfig.Object) string {
	typing := tsconfig.WithoutEmitOptions(options)
	for _, names := range [][]string{configLocationOptions, moduleMappingOptions, typePackageOptions} {
		for _, name := range names {
			typing.Delete(name)
		}
	}
	names := typing.Keys()
	jskit.SortStable(names, jskit.LocaleCompare)
	entries := make([]any, len(names))
	for index, name := range names {
		value, _ := typing.Get(name)
		entries[index] = []any{name, value}
	}
	return tsconfig.Stringify([]any{entries, typePackageFiles(host, options)})
}

// typePackageFiles are the type packages a program loads, by the declaration file each resolves to. Each package
// folder of a pnpm workspace has its own `node_modules/@types`, but they link to the same installed files when the
// versions match.
func typePackageFiles(host *resolutionHost, options *tsconfig.Object) []any {
	var names []string
	if types, ok := option(options, "types").([]any); ok {
		for _, name := range types {
			if text, isString := name.(string); isString {
				names = append(names, text)
			}
		}
	} else if !isNullish(option(options, "types")) {
		names = nil
	} else {
		for _, typeRoot := range effectiveTypeRoots(host, options) {
			names = append(names, host.fs.GetAccessibleEntries(typeRoot).Directories...)
		}
	}
	containingFile := tspath.CombinePaths(configFolder(host, options), inferredTypesFile)
	resolver := host.typeResolver(options)
	files := make([]string, len(names))
	for index, name := range names {
		files[index] = name
		if resolved, _ := resolver.ResolveTypeReferenceDirective(name, containingFile, 0, nil); resolved.IsResolved() {
			files[index] = resolved.ResolvedFileName
		}
	}
	jskit.SortStrings(files)
	result := make([]any, len(files))
	for index, file := range files {
		result[index] = file
	}
	return result
}

// effectiveTypeRoots is ts.getEffectiveTypeRoots(options, ts.sys): every ancestor's node_modules/@types, whether it
// exists or not, unless typeRoots names them.
func effectiveTypeRoots(host *resolutionHost, options *tsconfig.Object) []string {
	if typeRoots := option(options, "typeRoots"); truthy(typeRoots) {
		return stringList(typeRoots)
	}
	var typeRoots []string
	tspath.ForEachAncestorDirectory(tspath.NormalizePath(configFolder(host, options)), func(directory string) (any, bool) {
		typeRoots = append(typeRoots, tspath.CombinePaths(directory, "node_modules/@types"))
		return nil, false
	})
	return typeRoots
}

// configFolder is the folder of options.configFilePath, or the working directory without one.
func configFolder(host *resolutionHost, options *tsconfig.Object) string {
	if path, ok := option(options, "configFilePath").(string); ok {
		return tspath.GetDirectoryPath(tspath.NormalizeSlashes(path))
	}
	return host.currentDirectory
}

// moduleMapping is JSON.stringify([options.baseUrl, options.paths && [options.pathsBasePath, options.paths]]).
func moduleMapping(options *tsconfig.Object) string {
	var mapping any = option(options, "paths")
	if truthy(mapping) {
		mapping = []any{option(options, "pathsBasePath"), mapping}
	}
	return tsconfig.Stringify([]any{option(options, "baseUrl"), mapping})
}

// mapsSpecifier reports whether a key of options.paths names the specifier, matching up to its first `*`.
func mapsSpecifier(options *tsconfig.Object, specifier string) bool {
	paths, _ := option(options, "paths").(*tsconfig.Object)
	for _, pattern := range paths.Keys() {
		star := strings.Index(pattern, "*")
		if star < 0 {
			if pattern == specifier {
				return true
			}
			continue
		}
		if len(specifier) >= len(pattern)-1 && strings.HasPrefix(specifier, pattern[:star]) && strings.HasSuffix(specifier, pattern[star+1:]) {
			return true
		}
	}
	return false
}
