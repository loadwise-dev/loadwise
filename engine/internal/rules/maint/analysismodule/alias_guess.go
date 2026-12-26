package analysismodule

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
)

// explainUnresolvedImports gives context to an unreferenced file that an import could mean although nobody could follow
// it: 'Redux/middlewares' under an alias the scan did not read. No project declares such a dependency, and no other
// module fits the path better.
func explainUnresolvedImports(input rootunused.UnusedModulesInput, findings []*rule.Finding) {
	open := map[string][]*rule.Finding{}
	for _, finding := range findings {
		if finding.RuleID() == "unreferenced-file" && finding.String("contextualReason") == "" {
			name := moduleName(rootunused.ModulePath(finding.File()))
			open[name] = append(open[name], finding)
		}
	}
	if len(open) == 0 {
		return
	}
	modules := map[string][]string{}
	for _, file := range input.Files {
		module := rootunused.ModulePath(file)
		if name := moduleName(module); open[name] != nil {
			modules[name] = append(modules[name], module)
		}
	}
	declares := func(string) bool { return false }
	if input.PackageReach != nil {
		declares = input.PackageReach().Declares
	}
	explain := func(importer string, specifier string) {
		path := importedPath(specifier)
		if strings.HasPrefix(specifier, ".") || !strings.Contains(path, "/") {
			return
		}
		name := moduleName(path)
		if open[name] == nil || declares(specifier) {
			return
		}
		best := bestMatches(path, modules[name])
		for _, finding := range open[name] {
			if finding.String("contextualReason") == "" && finding.File() != importer && best[rootunused.ModulePath(finding.File())] {
				hideUnused(finding, importer+" imports `"+specifier+"`, which could not be resolved and may be this file. Check that import before removing it.")
			}
		}
	}
	for position, file := range input.Files {
		for _, unresolved := range input.Usages[position].Unresolved {
			explain(file, unresolved.Specifier)
		}
	}
	for position, file := range input.ImporterFiles {
		for _, unresolved := range input.ImporterUsages[position].Unresolved {
			explain(file, unresolved.Specifier)
		}
	}
}

// importedPath is the module path a specifier writes, in lower case since the folder behind an alias often differs in it.
func importedPath(specifier string) string {
	path := sourceExtensionAtEnd.ReplaceAllString(strings.TrimLeft(specifier, "@~#/"), "")
	return strings.ToLower(strings.TrimSuffix(path, "/index"))
}

func moduleName(module string) string { return strings.ToLower(nodepath.Posix.Basename(module)) }

// leastSharedSegments: a last segment such as `utils` alone fits too many modules.
const leastSharedSegments = 2

// bestMatches are the modules that have the most of the end of the path in common.
func bestMatches(path string, modules []string) map[string]bool {
	// All of the path but an alias in front of it has to fit.
	most, best := max(leastSharedSegments, strings.Count(path, "/")), map[string]bool{}
	for _, module := range modules {
		shared := sharedSegments(path, strings.ToLower(module))
		if shared > most {
			most, best = shared, map[string]bool{}
		}
		if shared == most {
			best[module] = true
		}
	}
	return best
}
