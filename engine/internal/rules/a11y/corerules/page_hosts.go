package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const (
	framedReason       = "The project loads this page only into a frame, and browsers ignore the viewport tag of a framed page."
	hiddenHostReason   = "The project loads this page only into a hidden browser or an offscreen document, so no one reads it."
	longestFrameTag    = 500
	longestCallContext = 200
)

var frameSource = regexp.MustCompile(`(?i)\bsrc\s*=`)

// The address after another attribute of the frame is not its source.
var nextAttribute = regexp.MustCompile(`["'}]\s+[\w:@.-]+\s*=\s*["'{]`)

// Server tags and arrows hold a `>` that does not end the frame tag.
var innerBracket = regexp.MustCompile(`%>|\?>|=>|->`)
var createdFrame = regexp.MustCompile(`([\w$]+)\s*=\s*[\w$.]*createElement\(\s*['"]iframe['"]`)
var offscreenAddress = regexp.MustCompile(`offscreen\s*\.\s*createDocument\s*\(\s*\{[^{}]*\burl\s*:\s*[^,{}]*$`)
var addressConstant = regexp.MustCompile(`([\w$]+)\s*[=:]\s*['"\x60][^'"\x60\n]*$`)
var loadedInto = regexp.MustCompile(`([\w$.]+)\s*\.\s*loadURI\(\s*[^()\n]*$`)

// markPageHost explains a finding that means nothing because of what shows the page.
func markPageHost(context *RuleContext, result *rule.Finding) {
	isViewport := result.RuleID() == "a11y-viewport-zoom-disabled"
	isLanguage := result.RuleID() == "a11y-html-missing-lang"
	document := context.Document
	if !isViewport && !isLanguage || result.String("contextualReason") != "" || context.FileSystem == nil ||
		!document.StandaloneHtml || !plainHtmlFile.Test(document.File) || !isAbsolutePath(document.File) {
		return
	}
	root := projectRoot(context)
	if root == "" {
		return
	}
	references := referencesOf(context, root)
	if references == nil {
		return
	}
	if reason := pageHostReason(references, document, isViewport); reason != "" {
		result.Set("contextualReason", reason)
	}
}

// pageHostReason tells what shows the page, for a viewport finding or else a language finding.
func pageHostReason(references *projectReferences, document *template.MarkupDocument, isViewport bool) string {
	page := tspath.NormalizePath(document.File)
	if isViewport {
		return viewportHostReason(references, page)
	}
	switch {
	case isFramedPlaceholder(document) && references.loadsIntoFrame(page):
		return framedPlaceholderReason
	case references.everyMention(page, isHiddenHostAddress):
		return hiddenHostReason
	}
	return ""
}

func viewportHostReason(references *projectReferences, page string) string {
	switch {
	case references.everyMention(page, isFrameAddress) && !references.isLinkedWithoutFileName(page), references.isSentToFrame(page):
		return framedReason
	case references.isDevtoolsPanel(page):
		return devtoolsPanelReason
	}
	return ""
}

func before(mention pageMention, length int) string {
	return mention.source[max(0, mention.start-length):mention.start]
}

// isFrameAddress: the address is the source of an `<iframe>` in markup, or of a frame that a script creates.
func isFrameAddress(mention pageMention) bool {
	leading := before(mention, longestFrameTag)
	if opening := strings.LastIndex(strings.ToLower(leading), "<iframe"); opening >= 0 {
		tag := innerBracket.ReplaceAllString(leading[opening:], " ")
		source := frameSource.FindStringIndex(tag)
		if source != nil && !strings.Contains(tag, ">") && !nextAttribute.MatchString(tag[source[1]:]) {
			return true
		}
	}
	line := leading[strings.LastIndexByte(leading, '\n')+1:]
	if !strings.Contains(line, "src") {
		return false
	}
	for _, frame := range createdFrame.FindAllStringSubmatch(mention.source, -1) {
		written := regexp.MustCompile(`(?:^|[^\w$.])` + regexp.QuoteMeta(frame[1]) + `\s*\.\s*(?:src\s*=|setAttribute\(\s*['"]src['"]\s*,)[^;]*$`)
		if written.MatchString(line) {
			return true
		}
	}
	return false
}

// isHiddenHostAddress: the address opens an offscreen document, or is loaded into a hidden browser.
func isHiddenHostAddress(mention pageMention) bool {
	leading := before(mention, longestCallContext)
	if offscreenAddress.MatchString(leading) {
		return true
	}
	if !strings.Contains(mention.source, "createHiddenBrowser") {
		return false
	}
	line := leading[strings.LastIndexByte(leading, '\n')+1:]
	if call := loadedInto.FindStringSubmatch(line); call != nil {
		return isHiddenBrowser(mention.source, call[1])
	}
	constant := addressConstant.FindStringSubmatch(line)
	return constant != nil && onlyLoadedHidden(mention, constant[1])
}

// onlyLoadedHidden: every other use of the constant loads it into a hidden browser.
func onlyLoadedHidden(mention pageMention, constant string) bool {
	uses := regexp.MustCompile(`(?:^|[^\w$])`+regexp.QuoteMeta(constant)+`(?:[^\w$]|$)`).FindAllStringIndex(mention.source, -1)
	loads := 0
	for _, use := range uses {
		start := strings.LastIndexByte(mention.source[:use[0]+1], '\n') + 1
		line, _, _ := strings.Cut(mention.source[start:], "\n")
		// The line that gives the constant its address is not a use of it.
		if strings.Contains(strings.ToLower(line), mention.address) {
			continue
		}
		call := loadedInto.FindStringSubmatch(mention.source[start : use[0]+1])
		if call == nil || !isHiddenBrowser(mention.source, call[1]) {
			return false
		}
		loads++
	}
	return loads > 0
}

// isHiddenBrowser: everything the script puts into the receiver is a hidden browser, or nothing.
func isHiddenBrowser(source, receiver string) bool {
	written := regexp.MustCompile(`(?:^|[^\w$.])`+regexp.QuoteMeta(receiver)+`\s*=([^=][^;\n]*)`).FindAllStringSubmatch(source, -1)
	hidden := false
	for _, value := range written {
		if noBrowser.MatchString(value[1]) {
			continue
		}
		if !hiddenBrowser.MatchString(value[1]) {
			return false
		}
		hidden = true
	}
	return hidden
}

var noBrowser = regexp.MustCompile(`^\s*(?:null|undefined|false)\s*$`)
var hiddenBrowser = regexp.MustCompile(`^\s*(?:await\s+)?[\w$.]*\bcreateHiddenBrowser\([^?|]*$`)
