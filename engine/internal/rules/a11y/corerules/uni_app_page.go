package corerules

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

type uniAppPageKey struct{}

// isUniAppSource looks for the three files every uni-app source folder holds side by side. Extensions and web
// manifests use the same names, so the two JSON files must also carry what uni-app writes into them.
func isUniAppSource(context *RuleContext, directory string) bool {
	holds := func(name, key string) bool {
		file := tspath.CombinePaths(directory, name)
		if !context.FileSystem.FileExists(file) {
			return false
		}
		text, read := context.FileSystem.ReadFile(file)
		return read && strings.Contains(text, key)
	}
	return holds("App.vue", "") && holds("manifest.json", `"appid"`) && holds("pages.json", `"pages"`)
}

var webAppEntries = []string{"index.html", "public/index.html", "vite.config.js", "vite.config.ts", "vue.config.js"}

// isWebApp: a folder with its own package and entry point is another application, even inside a uni-app repository.
func isWebApp(context *RuleContext, directory string) bool {
	exists := func(name string) bool { return context.FileSystem.FileExists(tspath.CombinePaths(directory, name)) }
	return exists("package.json") && slices.ContainsFunc(webAppEntries, exists)
}

// isUniAppPage is true inside a uni-app, whose `<button>` is the framework's own component: it never submits an HTML
// form.
func isUniAppPage(context *RuleContext) bool {
	document := context.Document
	if context.FileSystem == nil || !isAbsolutePath(document.File) ||
		!strings.HasSuffix(document.File, ".vue") && !strings.HasSuffix(document.File, ".nvue") {
		return false
	}
	return document.Memo(uniAppPageKey{}, func() any {
		directory := tspath.GetDirectoryPath(tspath.NormalizePath(document.File))
		for {
			if isUniAppSource(context, directory) {
				return true
			}
			if isWebApp(context, directory) {
				return false
			}
			parent := tspath.GetDirectoryPath(directory)
			if parent == directory {
				return false
			}
			directory = parent
		}
	}).(bool)
}
