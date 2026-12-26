package quality

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const missingFilesReason = "Every file this config names to compile is missing, so as written it type-checks nothing."

var compiledExtensions = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs", ".json", ".vue", ".svelte"}

// namesOnlyMissingFiles is true for a config such as `"include": ["vite.config.ts"]` beside a `vite.config.mts`.
// A wildcard or a folder can match files a build writes later, a base config hands its options to whoever
// extends it, and a config that extends one can inherit its `files` or `include`, so all stay reported.
func namesOnlyMissingFiles(context *scanContext, configFile string, config *configSource) bool {
	if len(parentsOf(config)) > 0 {
		return false
	}
	named := 0
	for _, property := range []string{"files", "include"} {
		declared := objectProperty(config.root, property)
		if declared == nil {
			continue
		}
		list := declared.Initializer()
		if !ast.IsArrayLiteralExpression(list) {
			return false
		}
		for _, entry := range list.Elements() {
			if !ast.IsStringLiteral(entry) || !isMissingFile(context, configFile, entry.Text()) {
				return false
			}
			named++
		}
	}
	return named > 0 && !extendedConfigs(context)[caseKey(context.fileSystem, configFile)]
}

func isMissingFile(context *scanContext, configFile string, entry string) bool {
	return !strings.ContainsAny(entry, "*?$") &&
		slices.Contains(compiledExtensions, strings.ToLower(tspath.GetAnyExtensionFromPath(entry, nil, false))) &&
		!isFile(context.fileSystem, resolvePath(tspath.GetDirectoryPath(configFile), entry))
}
