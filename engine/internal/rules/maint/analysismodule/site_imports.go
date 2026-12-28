package analysismodule

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// siteAlias is how the pages and scripts of a Docusaurus site write the folder of its configuration.
const siteAlias = "@site/"

// siteImports are the imports through @site. Docusaurus adds that alias itself, so tsconfig.json often lacks it.
func siteImports(files projectFiles, input rootunused.UnusedModulesInput) []model.ModuleImport {
	sites := map[string]bool{}
	for _, file := range files.inventory {
		if docusaurusConfigName(nodepath.Posix.Basename(file)) {
			sites[nodepath.Posix.Dirname(file)] = true
		}
	}
	if len(sites) == 0 {
		return nil
	}
	known := make(map[string]bool, len(files.jsFiles))
	for _, file := range files.jsFiles {
		known[file] = true
	}
	var imports []model.ModuleImport
	add := func(importer string, unresolved []model.UnresolvedImport) {
		for _, item := range unresolved {
			below, ofSite := strings.CutPrefix(item.Specifier, siteAlias)
			if !ofSite {
				continue
			}
			site, found := siteOf(importer, sites)
			if !found {
				return
			}
			if file := scriptAt(nodepath.Posix.Join(site, below), known); file != "" && file != importer {
				imports = append(imports, model.ModuleImport{To: file, Names: item.Names})
			}
		}
	}
	for index, file := range input.Files {
		add(file, input.Usages[index].Unresolved)
	}
	for index, file := range input.ImporterFiles {
		add(file, input.ImporterUsages[index].Unresolved)
	}
	return imports
}

func siteOf(file string, sites map[string]bool) (string, bool) {
	for folder := nodepath.Posix.Dirname(file); ; folder = nodepath.Posix.Dirname(folder) {
		if sites[folder] {
			return folder, true
		}
		if folder == "." || folder == "/" {
			return "", false
		}
	}
}

// scriptAt is the script that a bundler finds for a path without an extension: the file, or else the index of a folder.
func scriptAt(path string, known map[string]bool) string {
	for _, suffix := range []string{"", ".tsx", ".ts", ".jsx", ".js", ".mjs", "/index.tsx", "/index.ts", "/index.jsx", "/index.js"} {
		if known[path+suffix] {
			return path + suffix
		}
	}
	return ""
}
