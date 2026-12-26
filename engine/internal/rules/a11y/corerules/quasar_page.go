package corerules

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const quasarLanguageReason = "Quasar's language plugin sets lang on this page when the application starts, unless noHtmlAttrs is configured."

var quasarConfigFiles = []string{"quasar.config.js", "quasar.config.ts", "quasar.config.mjs", "quasar.config.cjs", "quasar.conf.js"}

// quasarSetsLanguage is true for the page that the Quasar CLI builds its application into.
func quasarSetsLanguage(fileSystem vfs.FS, document *template.MarkupDocument) bool {
	if fileSystem == nil || !isAbsolutePath(document.File) ||
		!strings.Contains(document.Text, "<!-- quasar:entry-point -->") && !strings.Contains(document.Text, `id="q-app"`) {
		return false
	}
	directory := nearestPackage(fileSystem, document.File)
	if directory == "" {
		return false
	}
	manifest, read := fileSystem.ReadFile(tspath.CombinePaths(directory, "package.json"))
	if !read || !strings.Contains(manifest, `"@quasar/app`) {
		return false
	}
	configured := slices.IndexFunc(quasarConfigFiles, func(name string) bool {
		return fileSystem.FileExists(tspath.CombinePaths(directory, name))
	})
	if configured < 0 {
		return false
	}
	config, read := fileSystem.ReadFile(tspath.CombinePaths(directory, quasarConfigFiles[configured]))
	return read && !strings.Contains(config, "noHtmlAttrs")
}
