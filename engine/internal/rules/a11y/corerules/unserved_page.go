package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// The rules about what a page shows its visitors, which say nothing where no visitor reads the page.
var visitorFacingRules = map[string]bool{
	"a11y-heading-level-skipped":     true,
	"a11y-img-missing-alt":           true,
	"a11y-link-text-not-descriptive": true,
	"a11y-svg-image-missing-name":    true,
	"a11y-viewport-zoom-disabled":    true,
}

const (
	testSourceReason     = "This file is named as a test, so its markup is test input. Check whether anyone but the tests sees it."
	unusedFolderReason   = "This file is in a folder the project names unused. Check that anything still loads it before editing it."
	libraryNotesReason   = "This is the read-me or change log that ships beside a script library, not a page of the application. Check the library before editing it."
	templateManualReason = "This is the documentation page that ships with a Creative Tim template, not a page of the application."
	redirectReason       = "This page sends visitors on as soon as it loads, so they do not read or zoom it."
	extensionPopupReason = "A browser extension manifest opens this page as its popup or side panel, where desktop browsers ignore the viewport tag."
	maxManifestLevels    = 3
)

var testSourceFile = regexp.MustCompile(`_(?:test|spec)\.[cm]?[jt]sx?$`)

// A call of a test runner. A component such as typing_test.tsx has the name of a test but none of these.
var testCall = regexp.MustCompile("(?m)(?:^|[^.\\w])(?:describe|it|test)(?:\\.\\w+)?\\s*\\(\\s*[\"'`]")
var unusedFolder = regexp.MustCompile(`(?i)(?:^|/)_?unused/`)

// Routers and feature folders are named after what a page shows, and a page can show unused things.
var featureFolder = regexp.MustCompile(`(?i)(?:^|/)(?:app|pages?|routes?|views?|features?|modules|screens)/(?:.*/)?_?unused/`)
var unusedWord = regexp.MustCompile(`(?i)unused`)
var libraryNotesPage = regexp.MustCompile(`(?i)/(?:read[ _-]?me|change[ _-]?log|release[ _-]?notes)\.html?$`)
var templateManualPage = regexp.MustCompile(`(?i)(?:^|/)documentation/[^/]+\.html?$`)
var immediateRefresh = regexp.MustCompile(`(?i)^\s*0(?:\.0*)?\s*[;,]\s*url\s*=\s*["']?\s*[^\s"'#?]`)
var popupEntry = regexp.MustCompile(`"(?:default_popup|default_path)"\s*:\s*"([^"]+)"`)

type unservedPageKey struct{}

// markUnservedPage explains a finding on a page that the project's visitors do not read.
func markUnservedPage(context *RuleContext, result *rule.Finding) {
	markPageHost(context, result)
	if !visitorFacingRules[result.RuleID()] || result.String("contextualReason") != "" {
		return
	}
	reason := context.Document.Memo(unservedPageKey{}, func() any { return unreadPageReason(context) }).(string)
	if reason == "" && result.RuleID() == "a11y-viewport-zoom-disabled" && isExtensionPopup(context) {
		reason = extensionPopupReason
	}
	if reason != "" {
		result.Set("contextualReason", reason)
	}
}

func unreadPageReason(context *RuleContext) string {
	document := context.Document
	path := projectPath(context)
	switch {
	case testSourceFile.MatchString(path) && testCall.MatchString(document.Text):
		return testSourceReason
	case inUnusedFolder(document, path):
		return unusedFolderReason
	case !document.StandaloneHtml || !plainHtmlFile.Test(document.File):
		return ""
	case redirectsAtOnce(document):
		return redirectReason
	case templateManualPage.MatchString(path) && strings.Contains(document.Text, "Creative Tim"):
		return templateManualReason
	case context.FileSystem == nil || !isAbsolutePath(document.File):
		return ""
	case assembledByMakefile(context):
		return assembledReason
	case libraryNotesPage.MatchString(tspath.NormalizePath(document.File)) && besideScripts(context):
		return libraryNotesReason
	}
	return ""
}

// inUnusedFolder is false for a page about unused things, which says so in its name or text.
func inUnusedFolder(document *template.MarkupDocument, path string) bool {
	return unusedFolder.MatchString(path) && !featureFolder.MatchString(path) &&
		!unusedWord.MatchString(tspath.GetBaseFileName(path)) && !unusedWord.MatchString(document.Text)
}

// redirectsAtOnce looks for a zero-delay refresh that every visitor's browser obeys: one inside noscript or a server
// condition only reaches some of them, and one to a part of the same page leaves them there.
func redirectsAtOnce(document *template.MarkupDocument) bool {
	if !strings.Contains(strings.ToLower(document.Text), "refresh") || serverTemplate.MatchString(document.Text) {
		return false
	}
	var found func(elements []*template.MarkupElement) bool
	found = func(elements []*template.MarkupElement) bool {
		return slices.ContainsFunc(elements, func(element *template.MarkupElement) bool {
			if element.TagName == "noscript" || element.TagName == "template" || element.IsConditional {
				return false
			}
			content, written := template.StaticAttributeText(element, "content")
			isRefresh := element.TagName == "meta" && written && template.IsStaticValue(element, "http-equiv", "refresh")
			return isRefresh && immediateRefresh.MatchString(content) || found(element.Children)
		})
	}
	return found(document.Roots)
}

// besideScripts is true for notes in a folder of scripts. Among other pages, or with a script or stylesheet of its own,
// the page belongs to a site or an application that shows it to people.
func besideScripts(context *RuleContext) bool {
	root, folder := projectRoot(context), tspath.GetDirectoryPath(tspath.NormalizePath(context.Document.File))
	if root == "" || !strings.HasPrefix(folder, root+"/") || loadsFiles(context.Document) {
		return false
	}
	files := context.FileSystem.GetAccessibleEntries(folder).Files
	return slices.ContainsFunc(files, func(name string) bool { return strings.HasSuffix(name, ".js") }) &&
		!slices.ContainsFunc(files, func(name string) bool {
			return plainHtmlFile.Test(name) && !libraryNotesPage.MatchString("/"+name)
		})
}

func loadsFiles(document *template.MarkupDocument) bool {
	return slices.ContainsFunc(template.WalkElements(document.Roots), func(element *template.MarkupElement) bool {
		return element.TagName == "link" || element.TagName == "script"
	})
}

// Firefox for Android and Safari on phones show popups as full pages that do honour the viewport.
var phoneBrowser = regexp.MustCompile(`"(?:gecko_android|safari)"`)

// isExtensionPopup: the nearest manifest above the page opens it in the toolbar or the side panel, and names no phone
// browser.
func isExtensionPopup(context *RuleContext) bool {
	document := context.Document
	if context.FileSystem == nil || !document.StandaloneHtml || !isAbsolutePath(document.File) {
		return false
	}
	page := tspath.NormalizePath(document.File)
	folder := tspath.GetDirectoryPath(page)
	for range maxManifestLevels {
		text, ok := context.FileSystem.ReadFile(tspath.CombinePaths(folder, "manifest.json"))
		if ok && strings.Contains(text, `"manifest_version"`) {
			return !phoneBrowser.MatchString(text) && opensAsPopup(text, folder, page)
		}
		folder = tspath.GetDirectoryPath(folder)
	}
	return false
}

func opensAsPopup(manifest, folder, page string) bool {
	return slices.ContainsFunc(popupEntry.FindAllStringSubmatch(manifest, -1), func(entry []string) bool {
		address, _, _ := strings.Cut(entry[1], "?")
		return tspath.CombinePaths(folder, strings.TrimPrefix(address, "/")) == page
	})
}
