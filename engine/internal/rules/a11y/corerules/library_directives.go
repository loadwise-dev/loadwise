package corerules

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const libraryDirectiveReason = "A directive of the component library makes this element a menu item with focus and Enter and Space activation."

// Attribute directives of Angular component libraries that give an element a role, focus and keyboard activation, by
// the package that declares them. Clarity's dropdown item is a menuitem its menu focuses with the arrow keys.
var interactiveDirectives = map[string]string{
	"clrdropdownitem": "@clr/angular",
}

type packageManifestKey struct{}

// madeInteractiveByDirective is true when the element carries such a directive and its package depends on the library.
func madeInteractiveByDirective(element *template.MarkupElement, context *RuleContext) bool {
	for _, attribute := range element.Attributes {
		library, known := interactiveDirectives[attribute.Name]
		if known && isDependency(packageManifest(context), library) {
			return true
		}
	}
	return false
}

// packageManifest is the package.json of the nearest package above the document, read once per document. Angular
// components sit deeper below their package than the pages nearestPackage looks for, so every folder up is tried.
func packageManifest(context *RuleContext) string {
	return context.Document.Memo(packageManifestKey{}, func() any {
		if context.FileSystem == nil || !isAbsolutePath(context.Document.File) {
			return ""
		}
		directory := tspath.GetDirectoryPath(tspath.NormalizePath(context.Document.File))
		for {
			if manifest, found := context.FileSystem.ReadFile(tspath.CombinePaths(directory, "package.json")); found {
				return manifest
			}
			parent := tspath.GetDirectoryPath(directory)
			if parent == directory {
				return ""
			}
			directory = parent
		}
	}).(string)
}
