package analysismodule

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

var expoConfigNames = []string{"app.json", "app.config.json", "app.config.js", "app.config.ts", "app.config.mjs", "app.config.cjs"}

// expoPluginEntries is the local config plugins that the app config of an Expo package names; Expo loads them by path.
func expoPluginEntries(fileSystem vfs.FS, root string, directory string) []string {
	entries := []string{}
	for _, name := range expoConfigNames {
		file := nodepath.Posix.Join(directory, name)
		for _, plugin := range configuredPlugins(fileSystem, root, file) {
			if strings.HasPrefix(plugin, ".") {
				// A plugin folder is loaded through its app.plugin.js.
				entries = append(entries, plugin, plugin+"/app.plugin.js")
			}
		}
	}
	return entries
}

func configuredPlugins(fileSystem vfs.FS, root string, file string) []string {
	if strings.HasSuffix(file, ".json") {
		config := readConfig(fileSystem, root, file)
		if expo, isObject := asJSONObject(valueOf(config, "expo")); isObject {
			config = expo
		}
		list, _ := valueOf(config, "plugins").([]any)
		plugins := []string{}
		for _, item := range list {
			// A plugin with options is a `[name, options]` pair.
			if pair, isPair := item.([]any); isPair && len(pair) > 0 {
				item = pair[0]
			}
			if name, isText := item.(string); isText {
				plugins = append(plugins, name)
			}
		}
		return plugins
	}
	sourceFile := parseScript(fileSystem, platformJoin(root, file))
	if sourceFile == nil {
		return nil
	}
	plugins := []string{}
	maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		if !ast.IsPropertyAssignment(node) || !ast.IsIdentifier(node.Name()) || node.Name().Text() != "plugins" {
			return
		}
		list := outerExpression(node.Initializer())
		if !ast.IsArrayLiteralExpression(list) {
			return
		}
		for _, element := range list.Elements() {
			if ast.IsArrayLiteralExpression(element) && len(element.Elements()) > 0 {
				element = element.Elements()[0]
			}
			if ast.IsStringLiteralLike(element) {
				plugins = append(plugins, element.Text())
			}
		}
	})
	return plugins
}
