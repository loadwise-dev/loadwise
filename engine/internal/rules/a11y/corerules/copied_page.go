package corerules

import (
	"regexp"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// Publishers whose packages projects copy whole, with their sample pages. They sign those pages in a comment.
var publisherNote = regexp.MustCompile(`(?i)^\s*(?:<!doctype[^>]*>\s*)?<!--[^>]*\bcopyright\s*(?:\(c\)|©)?[\s\d.,–-]*(?:CKSource|Sencha Inc)\b`)
var publisherOwnPackage = regexp.MustCompile(`(?i)"name"\s*:\s*"[^"]*(?:ckeditor|cksource|sencha)`)

// copiedPageReason says which other project wrote this page, or "".
func copiedPageReason(context *RuleContext) string {
	document := context.Document
	if !document.StandaloneHtml || !plainHtmlFile.Test(document.File) {
		return ""
	}
	if publisherNote.MatchString(document.Text[:min(generatorHeaderBytes, len(document.Text))]) && !belongsToPublisher(context) {
		return "The comment at the top says a library publisher wrote this page. Check the library before editing the copy."
	}
	return ""
}

func belongsToPublisher(context *RuleContext) bool {
	if context.FileSystem == nil {
		return false
	}
	manifest, _ := context.FileSystem.ReadFile(tspath.CombinePaths(nearestPackage(context.FileSystem, context.Document.File), "package.json"))
	return publisherOwnPackage.MatchString(manifest)
}
