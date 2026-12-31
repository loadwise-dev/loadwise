package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const (
	stampedReason   = "This page sits in a release folder and loads its files with a build number, so a release build wrote it. Change the source of the release instead."
	injectedReason  = "A bundler added the tags of this page, and its bundle and source map lie beside it. Change the template that the bundler reads instead."
	convertedReason = "This page is converted from the Markdown file of the same name beside it. Change that file and convert it again."
	printedReason   = "A script of this project prints this file line by line. Change the script instead."
	filledReason    = "A script of this project fills the template beside this page to write it. Change the template instead."
)

var (
	releaseFolder = regexp.MustCompile(`(?i)(?:^|/)releases?/`)
	stampedScript = regexp.MustCompile(`<script\b[^>]*\bsrc="([\w.-]+\.js)\?build=\d+"`)
	// Bundler plugins put their tags on the line of the closing tag, in a page that has the opening tag on another line.
	// People also type a whole short page on one line, so that is no proof.
	gluedHeadTag    = regexp.MustCompile(`(?m)^[ \t]*(?:<link\b[^>]*>|<script\b[^>]*></script>)+</head>`)
	gluedBodyScript = regexp.MustCompile(`(?m)^[ \t]*(?:<script\b[^>]*></script>)*<script\b[^>]*\bsrc="([\w.-]+\.js)(?:\?\w+)?"[^>]*></script></body>`)
)

// builtPageReason returns why a build or a script wrote a page, or a component that stands for one.
func (copies *Judge) builtPageReason(file string) string {
	extension := strings.ToLower(path.Ext(file))
	if !isPage(file) && extension != ".vue" {
		return ""
	}
	if copies.isWrittenByGoScript(file) {
		return writtenReason
	}
	if !isPage(file) {
		return ""
	}
	text := copies.recentText(file)
	switch {
	case copies.isStampedRelease(file, text):
		return stampedReason
	case copies.isInjectedPage(file, text):
		return injectedReason
	case copies.isConvertedMarkdown(file, text):
		return convertedReason
	case copies.isConcatenatedPage(file, text):
		return concatenatedReason
	case copies.isCopiedByBuild(file, text):
		return pageCopyReason
	case copies.isPrintedPage(file, text):
		return printedReason
	case copies.isFilledTemplate(file, text):
		return filledReason
	case copies.isCapturedPage(file, text):
		return capturedReason
	}
	return ""
}

func (copies *Judge) besides(file, name string) bool {
	return slices.Contains(copies.filesIn(path.Dir(file)), name)
}

// isStampedRelease wants a minified script behind the stamp: people number the scripts of their own page about releases
// by hand too.
func (copies *Judge) isStampedRelease(file, text string) bool {
	if !releaseFolder.MatchString(file) {
		return false
	}
	script := stampedScript.FindStringSubmatch(text)
	return script != nil && copies.besides(file, script[1]) && isPacked(copies.recentText(path.Join(path.Dir(file), script[1])))
}

func (copies *Judge) isInjectedPage(file, text string) bool {
	if !strings.Contains(text, "></head>") || !gluedHeadTag.MatchString(text) {
		return false
	}
	script := gluedBodyScript.FindStringSubmatch(text)
	return script != nil && copies.besides(file, script[1]) && copies.besides(file, script[1]+".map")
}
