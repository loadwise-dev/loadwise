package corerules

import (
	"encoding/json"
	"strings"
	"sync"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const preloadLanguageReason = "The preload script of every Electron window that opens this page sets the document language."

const unseenWindowReason = "The Electron windows that open this page are never on screen. Check whether a file printed or drawn from it needs a language."

// electronWindowLanguageReason judges a page by all the windows of its package that open it.
func electronWindowLanguageReason(fileSystem vfs.FS, document *template.MarkupDocument) string {
	directory := nearestPackage(fileSystem, document.File)
	if directory == "" || publishedPage.MatchString(document.Text) {
		return ""
	}
	manifest, _ := fileSystem.ReadFile(tspath.CombinePaths(directory, "package.json"))
	if !runsOnlyInElectron(manifest) {
		return ""
	}
	sources := electronSourcesOf(fileSystem, directory)
	windows := windowsOpening(sources.scripts, directory, tspath.NormalizePath(document.File))
	if len(windows) == 0 {
		return ""
	}
	if everyWindow(windows, func(window openingWindow) bool { return window.preloadSetsLanguage(sources.preloads) }) {
		return preloadLanguageReason
	}
	if everyWindow(windows, openingWindow.isOutOfSight) {
		return unseenWindowReason
	}
	return ""
}

// The template of electron-vite has a script typecheck:web, which makes nothing.
var checkingScript = regexp.MustCompile(`(?i)^(?:type-?check|check|lint|format|test)\b`)

func runsOnlyInElectron(manifestText string) bool {
	// Some applications take Electron from outside the package and only start it by name.
	if !strings.Contains(manifestText, `"electron`) && !strings.Contains(manifestText, `electron ."`) || mobilePackage.MatchString(manifestText) {
		return false
	}
	var manifest struct {
		Scripts map[string]any `json:"scripts"`
	}
	if json.Unmarshal([]byte(manifestText), &manifest) != nil {
		return false
	}
	for name := range manifest.Scripts {
		if webScript.MatchString(name) && !checkingScript.MatchString(name) {
			return false
		}
	}
	return true
}

func everyWindow(windows []openingWindow, holds func(openingWindow) bool) bool {
	for _, window := range windows {
		if !holds(window) {
			return false
		}
	}
	return true
}

// electronSources are the scripts of a package that name pages, and for each preload script whether it sets the language.
type electronSources struct {
	scripts  []*windowScript
	preloads map[string]bool
}

var electronSourcesKey = rule.NewKey[*sync.Map]("a11y.electron-window-sources")

// electronSourcesOf reads a package once per scan where programs may share what they read, since many pages ask.
func electronSourcesOf(fileSystem vfs.FS, directory string) electronSources {
	carrier, ok := fileSystem.(interface{ LoadwiseScan() *rule.Scan })
	if !ok || carrier.LoadwiseScan() == nil || !carrier.LoadwiseScan().SharesDiskAnswers {
		sources, _ := readElectronSources(fileSystem, directory)
		return sources
	}
	shared := electronSourcesKey.InScan(carrier.LoadwiseScan(), func() *sync.Map { return &sync.Map{} })
	if known, found := shared.Load(directory); found {
		return known.(electronSources)
	}
	sources, complete := readElectronSources(fileSystem, directory)
	if complete {
		shared.Store(directory, sources)
	}
	return sources
}

// A build configuration names the pages it copies and opens none.
var buildConfiguration = regexp.MustCompile(`\.config\.[cm]?[jt]s$`)

// readElectronSources gives nothing for a package it cannot read whole, since the part left out may open the page too.
func readElectronSources(fileSystem vfs.FS, directory string) (sources electronSources, complete bool) {
	sources.preloads = map[string]bool{}
	remaining := maxLanguageSources
	var current string
	visit := func(path string, _ vfs.DirEntry) bool {
		current = path
		return false
	}
	_, complete = searchSourceFolderExcept(fileSystem, directory, &remaining, visit, func(source string) bool {
		file := tspath.NormalizePath(current)
		if strings.Contains(source, ".htm") && !buildConfiguration.MatchString(file) {
			sources.scripts = append(sources.scripts, readWindowScript(file, source))
		}
		if strings.Contains(strings.ToLower(strings.TrimPrefix(file, directory)), "preload") {
			sources.preloads[file] = strings.Contains(source, "documentElement") && writesLanguageOnLoad(parseScript(file, source).Statements.Nodes)
		}
		return false
	})
	if !complete || remaining == 0 {
		return electronSources{}, complete
	}
	return sources, true
}
