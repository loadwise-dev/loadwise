package rootunused

import (
	"path"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// manifestModule is how `require('../package')` takes package.json, which holds no code.
const manifestModule = "package"

// unresolvedReach finds the import that could not be resolved and may be of a file. The files around a missing module
// count, because a missing module can use its neighbours.
type unresolvedReach struct {
	// folders are project folders; any file below one may be meant.
	folders *jskit.Map[string, architecture.UnresolvedProjectPath]
	// An alias such as `@/orders/total` can stand for any folder, but the path after it is known.
	aliasedModules, aliasedFolders map[string]architecture.UnresolvedProjectPath
	// named are imports such as `app-utils/total`, where a bundler gives a folder of the package a name of its own.
	named    map[rootSpecifier]*namedImport
	packages func() PackageReach
}

// namedImport is what the imports of one path take from it.
type namedImport struct {
	first architecture.UnresolvedProjectPath
	all   bool
	names map[string]bool
}

// anyPackage owns an import whose name can stand for a folder of any package.
const anyPackage = "*"

func newUnresolvedReach() *unresolvedReach {
	return &unresolvedReach{
		folders:        jskit.NewMap[string, architecture.UnresolvedProjectPath](),
		aliasedModules: map[string]architecture.UnresolvedProjectPath{},
		aliasedFolders: map[string]architecture.UnresolvedProjectPath{},
		named:          map[rootSpecifier]*namedImport{},
	}
}

func (reach *unresolvedReach) add(file string, unresolved []model.UnresolvedImport, isWorkspacePackage func(string) bool) {
	for position := range unresolved {
		if path.Base(unresolved[position].Specifier) == manifestModule {
			continue
		}
		// One at a time, because several imports can miss evidence in the same folder.
		for _, missing := range architecture.UnresolvedProjectPaths(file, unresolved[position:position+1], isWorkspacePackage) {
			reach.addMissing(missing, unresolved[position].AliasTargets == nil)
		}
	}
}

func (reach *unresolvedReach) addMissing(missing architecture.UnresolvedProjectPath, withoutTargets bool) {
	aliased := strings.HasPrefix(missing.Specifier, "@/") || strings.HasPrefix(missing.Specifier, "~/")
	if aliased && withoutTargets {
		module := sourceExtension.ReplaceAllString(path.Clean(missing.Specifier[2:]), "")
		addFirst(reach.aliasedModules, module, missing)
		if folder := path.Dir(module); folder != "." {
			addFirst(reach.aliasedFolders, folder, missing)
		}
		return
	}
	if withoutTargets && namesFolder(missing.Specifier) {
		// `../..` is the index of that folder, and not a file beside it.
		missing.Directory = path.Join(path.Dir(missing.File), missing.Specifier)
	}
	if !reach.folders.Has(missing.Directory) {
		reach.folders.Set(missing.Directory, missing)
	}
}

// addNamedFolders keeps the unresolved imports that start with the name of no package and end like one of the files.
func (reach *unresolvedReach) addNamedFolders(importers []string, usages []model.ModuleUsage, files []string, packages func() PackageReach) {
	titles := sync.OnceValue(func() map[string]bool {
		titles := make(map[string]bool, len(files))
		for _, listed := range files {
			titles[path.Base(ModulePath(listed))] = true
		}
		return titles
	})
	for position, usage := range usages {
		for _, item := range usage.Unresolved {
			if module, inFolder := moduleOfNamedFolder(item.Specifier); inFolder && titles()[path.Base(module)] {
				reach.packages = packages
				reach.addNamedFolder(module, importers[position], item)
			}
		}
	}
}

func (reach *unresolvedReach) addNamedFolder(module, importer string, item model.UnresolvedImport) {
	packages := reach.packages()
	if packages.OfLocalPackage != nil {
		if below, isLocal := packages.OfLocalPackage(item.Specifier); isLocal {
			below = strings.TrimSuffix(sourceExtension.ReplaceAllString(below, ""), "/index")
			reach.addNamed(rootSpecifier{owner: anyPackage, module: below}, importer, item)
			return
		}
	}
	if packages.Declares(item.Specifier) {
		return
	}
	reach.addNamed(rootSpecifier{owner: packages.PackageOf(importer), module: module}, importer, item)
	if strings.Contains(module, "/") {
		// One name is too common to look for it in the other packages.
		reach.addNamed(rootSpecifier{owner: anyPackage, module: module}, importer, item)
	}
}

func (reach *unresolvedReach) addNamed(key rootSpecifier, importer string, item model.UnresolvedImport) {
	known := reach.named[key]
	if known == nil {
		known = &namedImport{first: architecture.UnresolvedProjectPath{File: importer, Specifier: item.Specifier}, names: map[string]bool{}}
		reach.named[key] = known
	}
	known.all = known.all || item.Names.All
	for _, name := range item.Names.Names {
		known.names[name] = true
	}
}

// moduleOfNamedFolder is the path after the first part of a specifier that is written like a package name.
func moduleOfNamedFolder(specifier string) (string, bool) {
	folder, module, inFolder := strings.Cut(specifier, "/")
	if !inFolder || folder == "@" || strings.HasPrefix(folder, ".") || strings.ContainsAny(folder, "~#") || strings.ContainsAny(specifier, ":!") || analysis.IsNodeBuiltin(specifier) {
		return "", false
	}
	return strings.TrimSuffix(sourceExtension.ReplaceAllString(module, ""), "/index"), true
}

// ofUnusedFile looks for an import through the name of a folder that takes something the file has, or that only runs it.
func (reach *unresolvedReach) ofUnusedFile(file string, exports []model.ExportedName) (architecture.UnresolvedProjectPath, bool) {
	missing, found := reach.ofNamedFolder(file, "")
	for position := 0; position < len(exports) && !found; position++ {
		missing, found = reach.ofNamedFolder(file, exports[position].Name)
	}
	return missing, found
}

// ofNamedFolder looks for an import of an export through the name of a folder above its file, which can be the root of
// the project. An empty export name asks
// for an import that takes no name.
func (reach *unresolvedReach) ofNamedFolder(file string, export string) (architecture.UnresolvedProjectPath, bool) {
	if len(reach.named) == 0 {
		return architecture.UnresolvedProjectPath{}, false
	}
	owner, module := reach.packages().PackageOf(file), ModulePath(file)
	for start := 0; start >= 0; start = nextSegment(module, start) {
		for _, importer := range [...]string{owner, anyPackage} {
			found := reach.named[rootSpecifier{owner: importer, module: module[start:]}]
			if found != nil && (found.all || found.names[export] || export == "" && len(found.names) == 0) {
				return found.first, true
			}
		}
	}
	return architecture.UnresolvedProjectPath{}, false
}

func addFirst(found map[string]architecture.UnresolvedProjectPath, key string, missing architecture.UnresolvedProjectPath) {
	if _, known := found[key]; !known {
		found[key] = missing
	}
}

func namesFolder(specifier string) bool {
	return strings.HasPrefix(specifier, ".") && strings.Trim(specifier, "./") == ""
}

// of asks for the import that may be of a file, whatever it takes from it.
func (reach *unresolvedReach) of(file string) (architecture.UnresolvedProjectPath, bool) {
	for _, missing := range reach.folders.Values() {
		if missing.Directory == "." || strings.HasPrefix(file, missing.Directory+"/") {
			return missing, true
		}
	}
	if len(reach.aliasedModules) == 0 {
		return architecture.UnresolvedProjectPath{}, false
	}
	for _, module := range []string{sourceExtension.ReplaceAllString(file, ""), ModulePath(file)} {
		for start := 0; start >= 0; start = nextSegment(module, start) {
			if missing, known := reach.aliasedModules[module[start:]]; known {
				return missing, true
			}
		}
	}
	return reach.aliasOfFolder(path.Dir(file))
}

// aliasOfFolder looks for an aliased folder anywhere within a folder path.
func (reach *unresolvedReach) aliasOfFolder(folder string) (architecture.UnresolvedProjectPath, bool) {
	for ; folder != "."; folder = path.Dir(folder) {
		for start := 0; start >= 0; start = nextSegment(folder, start) {
			if missing, known := reach.aliasedFolders[folder[start:]]; known {
				return missing, true
			}
		}
	}
	return architecture.UnresolvedProjectPath{}, false
}

// nextSegment is where the part of a path after the one at start begins, or -1.
func nextSegment(text string, start int) int {
	slash := strings.IndexByte(text[start:], '/')
	if slash < 0 {
		return -1
	}
	return start + slash + 1
}
