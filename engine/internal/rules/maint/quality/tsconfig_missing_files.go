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
// Wildcards, folders, inherited inputs and configs used as bases stay reported.
func namesOnlyMissingFiles(context *scanContext, configFile string, config *configSource) bool {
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
	return named > 0 && !mayInheritInputs(context, configFile, config) &&
		!extendedConfigs(context)[caseKey(context.fileSystem, configFile)]
}

// A local include replaces the parent's include, but files is inherited independently.
func mayInheritInputs(context *scanContext, configFile string, config *configSource) bool {
	if objectProperty(config.root, "extends") == nil {
		return false
	}
	parents := parentsOf(config)
	if len(parents) != 1 || objectProperty(config.root, "include") == nil {
		return true
	}
	target, resolved := extendedTarget(context, configFile, parents[0])
	if !resolved {
		return true
	}
	base := readConfig(context, target)
	return base == nil || objectProperty(base.root, "extends") != nil || objectProperty(base.root, "files") != nil
}

func isMissingFile(context *scanContext, configFile string, entry string) bool {
	return !strings.ContainsAny(entry, "*?$") &&
		slices.Contains(compiledExtensions, strings.ToLower(tspath.GetAnyExtensionFromPath(entry, nil, false))) &&
		!isFile(context.fileSystem, resolvePath(tspath.GetDirectoryPath(configFile), entry))
}
