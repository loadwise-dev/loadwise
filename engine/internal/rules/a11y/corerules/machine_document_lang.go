package corerules

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

var verificationBody = regexp.MustCompile(`(?i)^\s*(?:<!doctype\s+html>\s*)?<html>\s*(?:<head>\s*(?:<meta\s+[^<>]+>\s*)*</head>\s*)?<body>\s*verification:\s*([a-z0-9_-]{12,})\s*</body>\s*</html>\s*$`)
var backgroundBootstrap = regexp.MustCompile(`(?i)^\s*(?:<!doctype\s+html>\s*)?<html>\s*<head>\s*(?:<meta\s+[^<>]+>\s*)*<script>\s*(?:global|window|globalThis)\.isBackground\s*=\s*true\s*;[^<]*</script>\s*</head>\s*<body>\s*</body>\s*</html>\s*$`)
var moduleLoader = regexp.MustCompile(`(?i)^\s*(?:<!doctype\s+html>\s*)?<html>\s*<body>\s*<script\s+type=["']module["']\s+src=["'](?:\./)?([\w.-]+\.m?js)["']\s*>\s*</script>\s*</body>\s*</html>\s*$`)

var redirectShell = regexp.MustCompile(`(?i)^\s*(?:<!doctype\s+html>\s*)?<html>\s*<head>\s*(?:<meta\s+[^<>]+>\s*)*<title>[^<>]*</title>\s*<script(?:\s+type=["']text/javascript["'])?>([^<]*)</script>\s*</head>\s*<body>\s*</body>\s*</html>\s*$`)
var routeReplacement = regexp.MustCompile(`^\s*(?://[^\n]*\n\s*)*` +
	`(?:(?:var|const|let)\s+\w+\s*=\s*(?:window\.location\.origin\.endsWith\(["']\.github\.io["']\)\s*\?\s*\d+\s*:\s*)?\d+\s*;?\s*)?` +
	`(?:var|const|let)\s+(\w+)\s*=\s*window\.location\s*;?\s*(\w+)\.replace\(\s*(\w+)\.protocol\s*\+([^;{}]+)\+\s*(\w+)\.hash\s*\)\s*;?\s*$`)

// Static hosting fallbacks move the requested path into a query string.
// Verify the redirect uses the location binding, not just a string replacement.
func redirectsRoute(text string) bool {
	shell := redirectShell.FindStringSubmatch(text)
	if shell == nil || !strings.Contains(shell[1], "spa-github-pages") {
		return false
	}
	call := routeReplacement.FindStringSubmatch(shell[1])
	if call == nil || call[1] != call[2] || call[1] != call[3] || call[1] != call[5] {
		return false
	}
	return strings.Contains(call[4], call[1]+".pathname") && strings.Contains(call[4], "/?/")
}

var staticRedirect = regexp.MustCompile(`^\s*(?:<!doctype\s+html>\s*)?<html>\s*<body>\s*<script>\s*window\.location(?:\.href)?\s*=\s*(?:"https?://[^"<>\\\s]+"|'https?://[^'<>\\\s]+')\s*;?\s*</script>\s*</body>\s*</html>\s*$`)
var translationCatalog = regexp.MustCompile(`^\s*{%\s*load i18n\s*%}\s*{#\s*(?i:(?:this (?:file|template) is )?(?:just|only) (?:used )?for translations?\.?)\s*#}\s*` +
	`<html>\s*(?:<span>\s*{%\s*trans\s+"[^"{}<>]+"\s*%}\s*</span>\s*)+</html>\s*$`)

// Match the entire shell for machine-only documents. Even a single visible
// fallback message can require a language for screen readers.
func machineDocumentLangReason(fs vfs.FS, document *template.MarkupDocument) string {
	file := tspath.NormalizeSlashes(document.File)
	base := tspath.GetBaseFileName(file)
	if strings.Contains(document.Text, "window.location") && staticRedirect.MatchString(strings.TrimPrefix(document.Text, "\uFEFF")) {
		return "This empty page redirects to a fixed URL. Check the language on the destination page."
	}
	if base == "i18n.html" && translationCatalog.MatchString(document.Text) {
		return "This file identifies itself as a translation catalog and contains only translation markers."
	}
	if base == "404.html" && redirectsRoute(document.Text) {
		return "This empty routing fallback redirects to a single-page app. Check the language on the destination page."
	}
	if strings.Contains(base, "_") {
		if marker := verificationBody.FindStringSubmatch(document.Text); marker != nil && strings.HasSuffix(file, "_"+marker[1]+".html") {
			return "This document contains only a site verification marker matching its filename."
		}
	}
	if strings.HasSuffix(file, "/background/index.html") && backgroundBootstrap.MatchString(document.Text) {
		return "This empty shell starts a background script. Check whether it ever displays content that needs a language."
	}
	if fs == nil || !isAbsolutePath(file) || !publishedPagePath.MatchString(file) {
		return ""
	}
	directory := tspath.GetDirectoryPath(file)
	if loader := moduleLoader.FindStringSubmatch(document.Text); loader != nil &&
		fs.FileExists(tspath.CombinePaths(directory, loader[1])) &&
		fs.FileExists(tspath.CombinePaths(directory, "dotnet.wasm")) &&
		fs.FileExists(tspath.CombinePaths(directory, "mono-config.json")) {
		return "This script-only document accompanies a WebAssembly runtime. Verify whether it ever renders a user interface."
	}
	if distributedLibraryPage(fs, document, directory) {
		return "This page appears to ship with a distributed library. Check the upstream template before editing the bundled HTML."
	}
	return ""
}

var libraryCanonical = regexp.MustCompile(`^https?://(?:www\.)?([\w-]+)\.[\w.-]+/?$`)
var bundledScript = regexp.MustCompile(`^(?:[\w-]+/)*[\w-]+\.min\.js$`)
var emptyLibraryBody = regexp.MustCompile(`(?i)</head>\s*<body(?:\s+[^<>]+)?>\s*</body>\s*</html>\s*$`)

// A minified dependency alone is common on first-party pages. Require its
// name to match the directory, canonical site and distribution notice.
func distributedLibraryPage(fs vfs.FS, document *template.MarkupDocument, directory string) bool {
	if !strings.Contains(document.Text, "canonical") || !strings.Contains(document.Text, ".min.js") || !emptyLibraryBody.MatchString(document.Text) {
		return false
	}
	name := tspath.GetBaseFileName(directory)
	canonical := false
	script := ""
	for _, element := range template.WalkElements(document.Roots) {
		switch element.TagName {
		case "link":
			if template.IsStaticValue(element, "rel", "canonical") {
				href, _ := template.StaticAttributeText(element, "href")
				host := libraryCanonical.FindStringSubmatch(href)
				canonical = host != nil && host[1] == name
			}
		case "script":
			src, _ := template.StaticAttributeText(element, "src")
			path, _, _ := strings.Cut(src, "?")
			if bundledScript.MatchString(path) && tspath.GetBaseFileName(path) == name+".min.js" {
				script = path
			}
		}
	}
	if !canonical || script == "" || !fs.FileExists(tspath.CombinePaths(directory, script)) || !fs.FileExists(tspath.CombinePaths(directory, "LICENSE")) {
		return false
	}
	notice, ok := fs.ReadFile(tspath.CombinePaths(directory, "NOTICE.txt"))
	return ok && strings.Contains(strings.ToLower(notice), "distributed "+strings.ToLower(name)+" library")
}
