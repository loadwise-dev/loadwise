package rootunused

import (
	"path"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// rootSpecifier is an unresolved import written like a package, and the package of the file that has it.
type rootSpecifier struct{ owner, module string }

type sourceRoot struct{ owner, folder string }

type sourceCandidate struct{ file, spelling string }

// sourceRootImports resolves imports such as `components/card` that a bundler looks up in a source folder of the
// package, where no compiler option says so. The name has to be the whole end of a file's path and not a declared
// dependency. When several files fit, the folder most of the package's other imports start from decides.
func sourceRootImports(importers []string, usages []model.ModuleUsage, files []string, packages func() PackageReach) []model.ModuleImport {
	wanted := map[string][]sourceCandidate{}
	for _, usage := range usages {
		for _, item := range usage.Unresolved {
			if module, bare := bareModule(item.Specifier); bare {
				wanted[path.Base(module)] = nil
			}
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	possible := false
	consider := func(file, spelling string) {
		name := path.Base(spelling)
		if found, isWanted := wanted[name]; isWanted {
			wanted[name] = append(found, sourceCandidate{file, spelling})
			possible = true
		}
	}
	for _, file := range files {
		spelling := strings.TrimSuffix(file, path.Ext(file))
		consider(file, spelling)
		if folder, index := strings.CutSuffix(spelling, "/index"); index {
			consider(file, folder)
		}
	}
	if !possible {
		return nil
	}

	reach := packages()
	matches := map[rootSpecifier][]sourceCandidate{}
	support := map[sourceRoot]int{}
	eachRootImport(importers, usages, wanted, func(importer string, module string, _ model.ImportedNames) {
		specifier := rootSpecifier{owner: reach.PackageOf(importer), module: module}
		if _, known := matches[specifier]; known {
			return
		}
		matches[specifier] = nil
		if reach.Declares(module) {
			return
		}
		for _, candidate := range wanted[path.Base(module)] {
			if folder, ends := strings.CutSuffix(candidate.spelling, "/"+module); ends && reach.PackageOf(candidate.file) == specifier.owner {
				matches[specifier] = append(matches[specifier], candidate)
				support[sourceRoot{specifier.owner, folder}]++
			}
		}
	})
	imports := []model.ModuleImport{}
	eachRootImport(importers, usages, wanted, func(importer string, module string, names model.ImportedNames) {
		specifier := rootSpecifier{owner: reach.PackageOf(importer), module: module}
		candidates := matches[specifier]
		if len(candidates) == 0 {
			return
		}
		target := slices.MaxFunc(candidates, func(left, right sourceCandidate) int {
			folderOf := func(candidate sourceCandidate) sourceRoot {
				return sourceRoot{specifier.owner, strings.TrimSuffix(candidate.spelling, "/"+module)}
			}
			return support[folderOf(left)] - support[folderOf(right)]
		}).file
		if target != importer {
			imports = append(imports, model.ModuleImport{To: target, Names: names})
		}
	})
	return imports
}

func eachRootImport(importers []string, usages []model.ModuleUsage, wanted map[string][]sourceCandidate, visit func(importer string, module string, names model.ImportedNames)) {
	for position, usage := range usages {
		for _, item := range usage.Unresolved {
			if module, bare := bareModule(item.Specifier); bare && len(wanted[path.Base(module)]) > 0 {
				visit(importers[position], module, item.Names)
			}
		}
	}
}

// bareModule is the specifier without a source extension, when it is written like a package name.
func bareModule(specifier string) (string, bool) {
	if specifier == "" || strings.ContainsAny(specifier[:1], "./@~#") || strings.ContainsAny(specifier, ":!") || analysis.IsNodeBuiltin(specifier) {
		return "", false
	}
	// A bare "index" would match every directory in the package.
	module := sourceExtension.ReplaceAllString(specifier, "")
	return module, module != "index"
}

// ModulePath is the path an import uses for a source file: no extension, and the folder for an index file.
func ModulePath(file string) string {
	return strings.TrimSuffix(strings.TrimSuffix(file, path.Ext(file)), "/index")
}
