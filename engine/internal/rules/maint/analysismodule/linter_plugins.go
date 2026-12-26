package analysismodule

import "strings"

// linterPluginLists are the options of a linter's JSON configuration that load modules. Its other paths say what to
// leave alone, so the search for file names does not read these configurations.
var linterPluginLists = map[string][]string{
	".oxlintrc.json":    {"jsPlugins"},
	".oxlintrc.jsonc":   {"jsPlugins"},
	".stylelintrc":      {"plugins", "extends", "processors"},
	".stylelintrc.json": {"plugins", "extends", "processors"},
	".prettierrc":       {"plugins"},
	".prettierrc.json":  {"plugins"},
	".prettierrc.json5": {"plugins"},
}

// linterPluginPaths are the project files a linter configuration loads, for the whole project or for some of its files.
func linterPluginPaths(name string, config jsonObject) []string {
	scopes := []jsonObject{config}
	if overrides, isList := valueOf(config, "overrides").([]any); isList {
		for _, value := range overrides {
			if override, isObject := asJSONObject(value); isObject {
				scopes = append(scopes, override)
			}
		}
	}
	var paths []string
	for _, scope := range scopes {
		for _, option := range linterPluginLists[name] {
			paths = append(paths, relativeModules(valueOf(scope, option))...)
		}
	}
	return paths
}

// relativeModules are the relative paths in a list of modules. An entry can be an object that also names the plugin.
func relativeModules(list any) []string {
	entries, isList := list.([]any)
	if !isList {
		entries = []any{list}
	}
	var paths []string
	for _, entry := range entries {
		if plugin, isObject := asJSONObject(entry); isObject {
			entry = valueOf(plugin, "specifier")
		}
		if module, _ := entry.(string); isRelativeModule(module) {
			paths = append(paths, module)
		}
	}
	return paths
}

func isRelativeModule(module string) bool {
	return strings.HasPrefix(module, "./") || strings.HasPrefix(module, "../")
}
