package corerules

import (
	"slices"
	"sync"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const renderedShellReason = "The server renders this application's whole document, whose root route sets lang, and the script of this page hydrates that document. Check whether another build serves this file as it is."

// Where file-based routers keep the component that renders the document.
var rootRouteFiles = []string{"src/routes/__root.tsx", "app/routes/__root.tsx", "app/root.tsx", "src/root.tsx"}

var renderedRoot = regexp.MustCompile(`<html\b[^<>]*`)
var writtenLanguage = regexp.MustCompile(`\slang=(?:["']\w|\{\s*[^\s}])`)
var emptyLanguage = regexp.MustCompile(`\slang=\{\s*(?:undefined|null|""|'')\s*\}`)
var hydratesDocument = regexp.MustCompile(`\bhydrateRoot\(\s*document\s*,`)

// renderToString is left out, since applications without a server render also write mails with it.
var rendersOnServer = regexp.MustCompile(`\b(?:renderRouterTo(?:Stream|String)|renderToPipeableStream|renderToReadableStream)\b`)

// These wrap the built index page itself into an application, so its own markup reaches people.
var shipsIndexPage = regexp.MustCompile(`"(?:@capacitor/|cordova|@ionic/|@tauri-apps/|electron)`)

// languageFromElsewhereReason says why the language of a page is decided by something other than its markup.
func languageFromElsewhereReason(fileSystem vfs.FS, document *template.MarkupDocument) string {
	if fileSystem == nil || !isAbsolutePath(document.File) {
		return ""
	}
	if isRenderedShell(fileSystem, document) {
		return renderedShellReason
	}
	return electronWindowLanguageReason(fileSystem, document)
}

// isRenderedShell: the index page of a server-rendering application only tells the server which assets to add.
func isRenderedShell(fileSystem vfs.FS, document *template.MarkupDocument) bool {
	directory := nearestPackage(fileSystem, document.File)
	if directory == "" || tspath.NormalizePath(document.File) != tspath.CombinePaths(directory, "index.html") ||
		!hasNoPageText(document.Text) || !mountPoint.MatchString(document.Text) || !rootRouteSetsLanguage(fileSystem, directory) {
		return false
	}
	manifest, _ := fileSystem.ReadFile(tspath.CombinePaths(directory, "package.json"))
	if shipsIndexPage.MatchString(manifest) {
		return false
	}
	for _, module := range pageModules(fileSystem, document) {
		source, err := system.ReadBoundedSource(fileSystem, module, "Page module")
		if err == nil && hydratesDocument.MatchString(withoutComments(source)) {
			return packageSourcesShow(fileSystem, document.File, serverRenderEvidence)
		}
	}
	return false
}

var serverRenderEvidence = sourceEvidence{
	key: rule.NewKey[*sync.Map]("a11y.package-server-render"),
	matches: func(source string) bool {
		return rendersOnServer.MatchString(source) && rendersOnServer.MatchString(withoutComments(source))
	},
}

// rootRouteSetsLanguage asks every root element of the file, since an error page often renders its own.
func rootRouteSetsLanguage(fileSystem vfs.FS, directory string) bool {
	for _, name := range rootRouteFiles {
		source, ok := fileSystem.ReadFile(tspath.CombinePaths(directory, name))
		if !ok {
			continue
		}
		roots := renderedRoot.FindAllString(withoutComments(source), -1)
		return len(roots) > 0 && !slices.ContainsFunc(roots, func(root string) bool {
			return !writtenLanguage.MatchString(root) || emptyLanguage.MatchString(root)
		})
	}
	return false
}
