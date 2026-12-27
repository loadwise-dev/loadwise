package corerules

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const libraryDirectiveReason = "A directive of the component library makes this element a menu item with focus and Enter and Space activation."

// Attribute directives of Angular component libraries that give an element a role, focus and keyboard activation, by
// the package that declares them. Clarity's dropdown item is a menuitem its menu focuses with the arrow keys.
var interactiveDirectives = map[string]string{
	"clrdropdownitem": "@clr/angular",
}

const translationDirectiveReason = "A directive of the translation library writes this element's text when the page renders. Check the message it supplies."

// Directives that replace the content of their element with a message, by the packages that declare them. The
// `translate` directives of other libraries and Vue's `v-t` are read with the markup.
var translationDirectives = map[string][]string{
	"transloco":   {"@jsverse/transloco", "@ngneat/transloco"},
	"[transloco]": {"@jsverse/transloco", "@ngneat/transloco"},
}

// translatedByDirective is true when the element asks a translation library of its package for its text.
func translatedByDirective(element *template.MarkupElement, context *RuleContext) bool {
	for _, attribute := range element.Attributes {
		libraries, known := translationDirectives[attribute.Name]
		if !known || attribute.Value.Kind == staticValueKind && strings.TrimSpace(attribute.Value.Text) == "" {
			continue
		}
		manifest := packageManifest(context)
		if slices.ContainsFunc(libraries, func(library string) bool { return isDependency(manifest, library) }) {
			return true
		}
	}
	return false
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
