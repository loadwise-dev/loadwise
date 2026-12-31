package corerules

import (
	"io/fs"
	"slices"
	"strings"
	"sync"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const (
	ui5LanguageReason        = "This page starts SAPUI5 or OpenUI5, which writes the lang of the html element from the active locale when it boots."
	translatedLanguageReason = "This page holds no words of its own and its text is filled by translation keys. The source of a script it loads, found by its file name, sets the document language; check that it does so at start."
)

var ui5Bootstrap = regexp.MustCompile(`(?i)<script\b[^<>]*\ssrc\s*=\s*["'](?:[^"']*/)?sap-ui-(?:core|custom)(?:-(?:nojquery|lean|dbg))*\.js\b`)
var i18nAttribute = regexp.MustCompile(`(?i)\sdata-i18n(?:-[\w-]+)?\s*=`)
var writtenTextAttribute = regexp.MustCompile(`(?i)\s(?:alt|title|placeholder|aria-label|value|label)\s*=\s*["']?[^"'\s>]`)
var adjacentRoots = regexp.MustCompile(`(?i)<html\b([^<>]*)>\s*<html\b([^<>]*)>`)
var givenLanguage = regexp.MustCompile(`(?i)\slang\s*=\s*["']?[\w{]`)

type mergedRootLanguageKey struct{}

// mergesRootLanguage is true for two html start tags in a row: a browser adds the attributes of the second to the root.
func mergesRootLanguage(document *template.MarkupDocument) bool {
	return document.Memo(mergedRootLanguageKey{}, func() any {
		if strings.Count(strings.ToLower(document.Text), "<html") < 2 {
			return false
		}
		for _, pair := range adjacentRoots.FindAllStringSubmatch(markupComment.ReplaceAllString(document.Text, " "), -1) {
			if givenLanguage.MatchString(pair[1]) || givenLanguage.MatchString(pair[2]) {
				return true
			}
		}
		return false
	}).(bool)
}

// startupLanguageReason says what gives the page its language while it starts.
func startupLanguageReason(fileSystem vfs.FS, document *template.MarkupDocument) string {
	markup := markupComment.ReplaceAllString(document.Text, " ")
	switch {
	case ui5Bootstrap.MatchString(markup):
		return ui5LanguageReason
	case isTranslatedShell(markup) && loadedSourceSetsLanguage(fileSystem, document):
		return translatedLanguageReason
	}
	return ""
}

var appMountID = regexp.MustCompile(`(?i)<div\b[^<>]*\bid=["'](?:root|app)["']`)

// bundledShellLanguageReason handles main HTML shells (such as public/index.html) where a bundler injects the entry
// script at build time and the entry module graph sets the document language.
func bundledShellLanguageReason(fileSystem vfs.FS, document *template.MarkupDocument) string {
	if fileSystem == nil || !isAbsolutePath(document.File) || !appMountID.MatchString(document.Text) {
		return ""
	}
	directory := nearestPackage(fileSystem, document.File)
	if directory == "" || !isMainPage(tspath.NormalizePath(document.File), directory) {
		return ""
	}
	if !packageSetsDocumentLanguage(fileSystem, document.File) {
		return ""
	}
	entries := pageModules(fileSystem, document)
	if len(entries) == 0 {
		return ""
	}
	if runs, _ := runsLanguageCode(fileSystem, directory, entries); runs {
		return "Code that this page loads sets the document language."
	}
	return ""
}

// isTranslatedShell: a script loads, and all that the markup would pronounce is named by a translation key.
func isTranslatedShell(markup string) bool {
	if !i18nAttribute.MatchString(markup) || !externalScript.MatchString(markup) {
		return false
	}
	visible := visibleMarkup(markup)
	return !writtenTextAttribute.MatchString(visible) && len(wordsOf(visible)) == 0
}

// loadedSourceSetsLanguage follows the scripts of the page, or for those that a build writes the sources of their name.
// That some code of the package sets a language proves nothing, since each page of an extension has a bundle of its own.
func loadedSourceSetsLanguage(fileSystem vfs.FS, document *template.MarkupDocument) bool {
	if !packageSetsDocumentLanguage(fileSystem, document.File) {
		return false
	}
	directory := nearestPackage(fileSystem, document.File)
	if modules := pageModules(fileSystem, document); len(modules) > 0 {
		runs, _ := runsLanguageCode(fileSystem, directory, modules)
		return runs
	}
	for _, element := range template.WalkElements(document.Roots) {
		address, linked := template.StaticAttributeText(element, "src")
		if element.TagName != "script" || !linked || strings.Contains(address, "//") {
			continue
		}
		address, _, _ = strings.Cut(address, "?")
		sources := sourcesOfBundle(fileSystem, directory, tspath.NormalizePath(document.File), sourceStem(address))
		if len(sources) > 0 && !slices.ContainsFunc(sources, func(source string) bool {
			runs, _ := runsLanguageCode(fileSystem, directory, []string{source})
			return !runs
		}) {
			return true
		}
	}
	return false
}

func sourceStem(path string) string {
	stem, _, _ := strings.Cut(tspath.GetBaseFileName(path), ".")
	return stem
}

// sourcesOfBundle are the sources with the file name of a built script. Where several have it, or the name is one that
// every folder uses, only those in a folder named like the page or like one of its folders count.
func sourcesOfBundle(fileSystem vfs.FS, directory, page, stem string) []string {
	var named, near []string
	places := append(foldersBelow(directory, page), sourceStem(page))
	for _, source := range packageSourcePaths(fileSystem, directory) {
		if sourceStem(source) != stem {
			continue
		}
		named = append(named, source)
		if slices.ContainsFunc(foldersBelow(directory, source), func(folder string) bool {
			return folder != "src" && slices.Contains(places, folder)
		}) {
			near = append(near, source)
		}
	}
	if len(named) == 1 && stem != "index" {
		return named
	}
	return near
}

func foldersBelow(directory, file string) []string {
	return strings.Split(strings.Trim(strings.TrimPrefix(tspath.GetDirectoryPath(file), directory), "/"), "/")
}

var packageSourcePathsKey = rule.NewKey[*sync.Map]("a11y.package-source-paths")

// packageSourcePaths lists a package's own sources once per scan where programs may share what they read.
func packageSourcePaths(fileSystem vfs.FS, directory string) []string {
	carrier, ok := fileSystem.(interface{ LoadwiseScan() *rule.Scan })
	if !ok || carrier.LoadwiseScan() == nil || !carrier.LoadwiseScan().SharesDiskAnswers {
		return listPackageSources(fileSystem, directory)
	}
	shared := packageSourcePathsKey.InScan(carrier.LoadwiseScan(), func() *sync.Map { return &sync.Map{} })
	listed, _ := shared.LoadOrStore(directory, sync.OnceValue(func() []string { return listPackageSources(fileSystem, directory) }))
	return listed.(func() []string)()
}

func listPackageSources(fileSystem vfs.FS, directory string) []string {
	var sources []string
	for _, folder := range applicationFolders {
		root := tspath.CombinePaths(directory, folder)
		if !fileSystem.DirectoryExists(root) {
			continue
		}
		_ = fileSystem.WalkDir(root, func(path string, entry vfs.DirEntry, err error) error {
			switch {
			case err != nil:
			case entry.IsDir() && entry.Name() == "node_modules":
				return fs.SkipDir
			case len(sources) == maxLanguageSources:
				return fs.SkipAll
			case !entry.IsDir() && isLanguageSource(entry.Name()):
				sources = append(sources, tspath.NormalizePath(path))
			}
			return nil
		})
	}
	return sources
}
