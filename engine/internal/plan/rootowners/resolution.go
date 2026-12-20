package rootowners

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/module"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/cachedvfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// resolutionHost is ts.sys for the resolvers: the real file system, cached for one planning pass, and process.cwd().
type resolutionHost struct {
	fs               vfs.FS
	currentDirectory string
}

func newResolutionHost() *resolutionHost {
	return &resolutionHost{fs: cachedvfs.From(osvfs.FS()), currentDirectory: workingDirectory()}
}

func (host *resolutionHost) FS() vfs.FS                  { return host.fs }
func (host *resolutionHost) GetCurrentDirectory() string { return host.currentDirectory }

// typeResolver resolves type reference directives as ts.resolveTypeReferenceDirective(name, file, options, ts.sys).
func (host *resolutionHost) typeResolver(options *tsconfig.Object) *module.Resolver {
	return module.NewResolver(host, compilerOptions(options), "", "")
}

// moduleResolver is ts.resolveModuleName(specifier, file, options, ts.sys, cache) for one config. tsgo dropped
// `baseUrl` and resolves `paths` slightly differently, so both TypeScript 6 steps run here: a name a `paths` pattern
// matches tries each substitution (and never `baseUrl`), any other bare name tries `baseUrl`, each candidate loading
// like a relative import; what neither resolves goes on to tsgo's package lookup without them.
type moduleResolver struct {
	host *resolutionHost
	// lookup resolves without paths; candidates loads an absolute candidate, so it also leaves out rootDirs.
	lookup, candidates *module.Resolver
	paths              *collections.OrderedMap[string, []string]
	patterns           *module.ParsedPatterns
	pathsBase          string
	baseURL            string
	preserveSymlinks   bool
	moduleSuffixes     []string
}

func newModuleResolver(host *resolutionHost, options *tsconfig.Object) *moduleResolver {
	converted := compilerOptions(options)
	resolver := &moduleResolver{
		host:             host,
		candidates:       module.NewResolver(host, converted, "", ""),
		preserveSymlinks: converted.PreserveSymlinks == core.TSTrue,
		moduleSuffixes:   converted.ModuleSuffixes,
	}
	resolver.lookup = resolver.candidates
	if rootDirs := option(options, "rootDirs"); !isNullish(rootDirs) {
		withRootDirs := compilerOptions(options)
		withRootDirs.RootDirs = stringList(rootDirs)
		resolver.lookup = module.NewResolver(host, withRootDirs, "", "")
	}
	if baseURL, ok := option(options, "baseUrl").(string); ok {
		resolver.baseURL = baseURL
	}
	if resolver.paths = pathMappings(options); resolver.paths != nil {
		resolver.patterns = module.TryParsePatterns(resolver.paths)
		resolver.pathsBase = resolver.baseURL
		if resolver.pathsBase == "" {
			resolver.pathsBase, _ = option(options, "pathsBasePath").(string)
		}
		if resolver.pathsBase == "" {
			resolver.pathsBase = host.currentDirectory
		}
	}
	return resolver
}

// resolve returns the resolved file name, or "" when the name does not resolve.
func (r *moduleResolver) resolve(specifier, file string) string {
	matched := false
	if r.paths != nil && !tspath.PathIsRelative(specifier) {
		if pattern := module.MatchPatternOrExact(r.patterns, specifier); pattern.IsValid() {
			matched = true
			if resolved := r.fromPaths(pattern, specifier, file); resolved != "" {
				return r.realFileName(resolved, specifier)
			}
		}
	}
	if !matched && r.baseURL != "" && !tspath.IsExternalModuleNameRelative(specifier) {
		candidate := tspath.NormalizePath(tspath.CombinePaths(r.baseURL, specifier))
		if resolved := r.load(candidate, file); resolved != "" {
			return r.realFileName(resolved, specifier)
		}
	}
	resolved, _ := r.lookup.ResolveModuleName(specifier, file, core.ResolutionModeNone, nil)
	return resolved.ResolvedFileName
}

// fromPaths is tryLoadModuleUsingPaths: the first substitution of the matched pattern that loads.
func (r *moduleResolver) fromPaths(pattern core.Pattern, specifier, file string) string {
	matchedStar := ""
	if pattern.StarIndex >= 0 {
		matchedStar = pattern.MatchedText(specifier)
	}
	for _, substitution := range r.paths.GetOrZero(pattern.Text) {
		path := substitution
		if matchedStar != "" {
			path = strings.Replace(substitution, "*", matchedStar, 1)
		}
		candidate := tspath.NormalizePath(tspath.CombinePaths(r.pathsBase, path))
		if tspath.TryGetExtensionFromPath(substitution) != "" {
			if found := r.tryFile(candidate); found != "" {
				return found
			}
		}
		if resolved := r.load(candidate, file); resolved != "" {
			return resolved
		}
	}
	return ""
}

// load is nodeLoadModuleByRelativeName of an absolute candidate, which tsgo runs for a relative module name.
func (r *moduleResolver) load(candidate, file string) string {
	resolved, _ := r.candidates.ResolveModuleName(candidate, file, core.ResolutionModeNone, nil)
	return resolved.ResolvedFileName
}

// tryFile is tryFile: the candidate itself, or with each module suffix before its extension.
func (r *moduleResolver) tryFile(candidate string) string {
	if len(r.moduleSuffixes) == 0 {
		if r.host.fs.FileExists(candidate) {
			return candidate
		}
		return ""
	}
	extension := tspath.TryGetExtensionFromPath(candidate)
	base := strings.TrimSuffix(candidate, extension)
	for _, suffix := range r.moduleSuffixes {
		if name := base + suffix + extension; r.host.fs.FileExists(name) {
			return name
		}
	}
	return ""
}

// realFileName is the real path TypeScript reports for a bare name that resolved inside node_modules, unless the
// two differ only in case or symlinks are preserved.
func (r *moduleResolver) realFileName(resolved, specifier string) string {
	if r.preserveSymlinks || !strings.Contains(resolved, "/node_modules/") || tspath.IsExternalModuleNameRelative(specifier) {
		return resolved
	}
	real := tspath.NormalizePath(r.host.fs.Realpath(resolved))
	options := tspath.ComparePathsOptions{UseCaseSensitiveFileNames: r.host.fs.UseCaseSensitiveFileNames(), CurrentDirectory: r.host.currentDirectory}
	if tspath.ComparePaths(resolved, real, options) == 0 {
		return resolved
	}
	return real
}
