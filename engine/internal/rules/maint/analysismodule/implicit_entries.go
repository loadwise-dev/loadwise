package analysismodule

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// Model just the entry that the platform loads so
// other exports and helpers in the same directory still get checked.
func platformFunctionImports(files projectFiles, usages []model.ModuleUsage) []model.ModuleImport {
	netlify := slices.Contains(files.inventory, "netlify.toml")
	vercel := slices.Contains(files.inventory, "vercel.json")
	var imports []model.ModuleImport
	for index, file := range files.jsFiles {
		if name, found := strings.CutPrefix(file, "supabase/functions/"); found {
			if folder, rest, ok := strings.Cut(name, "/"); ok && !strings.HasPrefix(folder, "_") && rest == "index.ts" {
				imports = append(imports, model.ModuleImport{To: file})
			}
			continue
		}
		name, found := strings.CutPrefix(file, "netlify/functions/")
		netlifyEntry := found && !strings.Contains(name, "/")
		if !(netlifyEntry || vercel && strings.HasPrefix(file, "api/")) || !(strings.HasSuffix(file, ".ts") || strings.HasSuffix(file, ".js")) {
			continue
		}
		if netlifyEntry && netlify && slices.ContainsFunc(usages[index].Exports, isCommonJSHandler) {
			imports = append(imports, model.ModuleImport{To: file, Names: model.ImportedNames{Names: []string{"handler"}}})
		} else if slices.ContainsFunc(usages[index].Exports, func(exported model.ExportedName) bool { return exported.Name == "default" }) {
			imports = append(imports, model.ModuleImport{To: file, Names: model.ImportedNames{Names: []string{"default"}}})
		}
	}
	return imports
}

func isCommonJSHandler(exported model.ExportedName) bool {
	return exported.Name == "handler" && slices.Contains(exported.ExposedBy, "default")
}
