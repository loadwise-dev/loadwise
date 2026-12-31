package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

var refreshesAtOnce = regexp.MustCompile(`(?i)<meta\s[^<>]*http-equiv=["']?refresh["']?\s[^<>]*content=["']?\s*0\s*[;,:]`)

// A variable that stands alone between the tags of the head can hold any markup or script.
var headVariable = regexp.MustCompile(`(?m)^\s*(?:\{\{-?\s*\.?[A-Za-z][\w.]*\s*-?\}\}|<%[-=]\s*[\w.]+\s*%>)\s*$`)
var headEnd = regexp.MustCompile(`(?i)</head\s*>`)

func serverFillsHead(text string) bool {
	head := headEnd.FindStringIndex(text)
	return head != nil && headVariable.MatchString(text[:head[0]]) && hasNoPageText(headVariable.ReplaceAllString(text, ""))
}

// Word processors name their page rules; a layout written for a printer does not.
var printRule = regexp.MustCompile(`@page\s*(?::\w+\s*)?\{`)
var developmentNote = regexp.MustCompile(`(?i)\bnot (?:be )?(?:a )?part of the (?:production |release |final )?(?:build|bundle|release)\b|\bnot (?:used|included|shipped) in production\b`)

var splashPath = regexp.MustCompile(`(?i)(?:^|[\\/_.-])splash(?:[_.-]?(?:screen|page|window))?\.html?$`)
var imageText = regexp.MustCompile(`(?i)\s(?:alt|title)\s*=\s*(?:"[^"]*"|'[^']*')`)

// Browser extensions and downloads run code in pages with these names, which never come to the front. A folder called
// sandbox is as often a playground for developers.
var unseenPath = regexp.MustCompile(`(?i)(?:^|[/_.-])(?:(?:offscreen|background)(?:/index)?|sandbox)\.html?$`)

// Files a service fetches: probes that time a content network, and proofs that a site belongs to its owner. A proof holds
// a token, and an article about verification has more to say.
var machineReadPath = regexp.MustCompile(`(?i)(?:^|/)(?:(?:akamai-)?(?:sureroute|sla)-test-object|[\w.-]*(?:domain|site)-verification)\.html?$`)

const maxProofWords = 3

// PurgeCSS reads sample markup to learn which styles a site uses. A folder that holds samples says of what in its name;
// one named after the tool alone can be about it, as can any on a documentation site.
var purgeInputPath = regexp.MustCompile(`(?i)(?:^|/)purge-?css[_-][\w-]+/`)
var documentationPath = regexp.MustCompile(`(?i)(?:^|[/_-])(?:docs?|documentation|website|site|guides?)[/_-]`)
var benchmarkPath = regexp.MustCompile(`(?i)(?:^|/)(?:bench|benchmarks?)/`)
var legalTextName = regexp.MustCompile(`(?i)<title[^<>]*>[^<]*\b(?:public|software|apache) licen[cs]e\b|<pre>\s*Apache License\s+Version`)

// unpublishedPageReason covers pages that never open as a page: a script host, a layout a program prints, or
// a comment that keeps them out of the release.
func unpublishedPageReason(document *template.MarkupDocument, scopedPath string) string {
	text := document.Text
	switch {
	case !document.StandaloneHtml || !plainHtmlFile.Test(document.File):
		return ""
	case !titledOrStyled.MatchString(text) && bodyHoldsOnlyScripts(document):
		return "The page body holds nothing but scripts. Check whether it ever shows content."
	case printRule.MatchString(text) && !scriptTag.MatchString(text):
		return "This page is laid out for printing. Check whether a program renders it, and in which language."
	case legalTextName.MatchString(text) && strings.Contains(strings.ToLower(text), "contributor"):
		return "This page is a copy of a published license. Its publisher owns the markup."
	case splashPath.MatchString(document.File) && hasNoPageText(imageText.ReplaceAllString(text, " ")):
		return "This page looks like a splash screen, shown only until the application opens."
	case unseenPath.MatchString(scopedPath) && hasNoPageText(text):
		return "The name of this page says a script opens it out of sight. Check whether anyone reads it."
	case benchmarkPath.MatchString(scopedPath):
		return "This page belongs to a benchmark, which a program opens."
	case machineReadPath.MatchString(scopedPath) && len(wordsOf(visibleMarkup(text))) <= maxProofWords:
		return "The name of this page says a service fetches it. Check whether anyone reads it."
	case developmentNote.MatchString(text):
		return "A comment says this page is not part of the released product."
	}
	return ""
}

// loadsOwnScript is true for a page that runs the project's code, not only libraries from another site.
func loadsOwnScript(document *template.MarkupDocument) bool {
	for _, element := range template.WalkElements(document.Roots) {
		if element.TagName != "script" {
			continue
		}
		source, written := template.StaticAttributeText(element, "src")
		if written && source != "" && !strings.Contains(source, "//") || template.IsStaticValue(element, "type", "module") {
			return true
		}
	}
	return false
}

var framedPagePath = regexp.MustCompile(`(?i)(?:^|[/_.-])i?frames?(?:[_.-][\w.-]*)?(?:/[\w.-]+)?\.html?$|/webviews?/(?:[^/]+/)*[^/]+\.html?$|(?:^|[/_.-])widget\.html?$`)
var titledOrStyled = regexp.MustCompile(`(?i)<title[\s>]|<link\s[^<>]*stylesheet|<style[\s>]`)

// framedPageReason: browsers read the viewport only from the top page, so the tag of a page shown inside a frame, or
// of one with nothing on it, limits nobody.
func framedPageReason(context *RuleContext) string {
	document := context.Document
	if !document.StandaloneHtml || !plainHtmlFile.Test(document.File) {
		return ""
	}
	if framedPagePath.MatchString(projectPath(context)) {
		return "This page appears to be loaded inside a frame, where browsers ignore its viewport tag. Check whether people also open it directly."
	}
	if !titledOrStyled.MatchString(document.Text) && bodyHoldsOnlyScripts(document) {
		return "The page body holds nothing but scripts. Check whether it ever shows content to zoom."
	}
	return ""
}

func bodyHoldsOnlyScripts(document *template.MarkupDocument) bool {
	for _, element := range template.WalkElements(document.Roots) {
		if element.TagName != "body" {
			continue
		}
		for _, child := range element.Children {
			if child.TagName != "script" && child.TagName != "noscript" {
				return false
			}
		}
		return len(element.Children) > 0 && hasNoPageText(document.Text)
	}
	return false
}

var programmaticPick = regexp.MustCompile(`(?i)(?:input|file|upload|picker)\w*(?:\.current|\.value|\.nativeElement)?[?!]?\.click\(\)`)

var visuallyHiddenClass = regexp.MustCompile(`(?i)sr-only|visually-?hidden|screen-?reader`)

// mayBeTakenOffPage: a class or style of its own can hide the picker. One that hides it only from view leaves it exposed.
func mayBeTakenOffPage(element *template.MarkupElement, document *template.MarkupDocument) bool {
	// Styles in the same file are read by the check for elements that are not displayed.
	if strings.Contains(document.Text, "<style") || strings.Contains(document.Text, "makeStyles(") {
		return false
	}
	class := template.AttributeNamed(element, "class")
	if class == nil {
		return template.HasAttribute(element, "style")
	}
	return !visuallyHiddenClass.MatchString(template.WrittenValue(document, class))
}

// unusableFieldReason: nobody types into the field itself.
func unusableFieldReason(element *template.MarkupElement, document *template.MarkupDocument) string {
	if _, disabled := template.StaticAttributeText(element, "disabled"); disabled && template.HasAttribute(element, "readonly") {
		return "The field is always disabled and read-only here, so it shows a value and asks for nothing."
	}
	if element.TagName == "input" && template.IsStaticValue(element, "type", "file") && programmaticPick.MatchString(document.Text) && mayBeTakenOffPage(element, document) {
		return "Another control opens this file picker from a script. Check whether the input itself is visible, and that the control has a name."
	}
	return ""
}
