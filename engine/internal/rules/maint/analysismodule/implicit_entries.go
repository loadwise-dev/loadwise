package analysismodule

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// The platform calls the CommonJS handler directly. Model just that import so
// other exports and helpers in the same directory still get checked.
func netlifyFunctionImports(files projectFiles, usages []model.ModuleUsage) []model.ModuleImport {
	if !slices.Contains(files.inventory, "netlify.toml") {
		return nil
	}
	var imports []model.ModuleImport
	for index, file := range files.jsFiles {
		name, found := strings.CutPrefix(file, "netlify/functions/")
		if !found || strings.Contains(name, "/") || !(strings.HasSuffix(name, ".ts") || strings.HasSuffix(name, ".js")) {
			continue
		}
		if slices.ContainsFunc(usages[index].Exports, isCommonJSHandler) {
			imports = append(imports, model.ModuleImport{To: file, Names: model.ImportedNames{Names: []string{"handler"}}})
		}
	}
	return imports
}

func isCommonJSHandler(exported model.ExportedName) bool {
	return exported.Name == "handler" && slices.Contains(exported.ExposedBy, "default")
}
