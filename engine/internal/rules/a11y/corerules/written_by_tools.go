package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const (
	generatorHeaderBytes  = 4096
	minifiedLineBytes     = 1000
	minimumMinifiedLength = 4000
)

const documentationTools = `gdal2tiles|typedoc|jsdoc|docco|doxygen|javadoc|apidoc|sphinx|esdoc|fontello|swagger|redoc`

// Programs that write whole pages. Drawing programs are left out: their comments come along with a pasted image.
const pageTools = documentationTools + `|asciidoctor|docutils|dreamweaver|folium|frontpage|gitbook|google web designer|httrack|icofont|icomoon|latex2html|libreoffice|makeinfo|(?:microsoft|ms) (?:excel|office|publisher|word)|mkdocs|nbconvert|openoffice|pandoc|pdf2htmlex|singlefile|tex4ht|texinfo`

// People sign pages too ("Created by Jane Doe, 2024"), so these words need a page tool or a version number after them.
const signedTool = `(?:exported|produced|created) (?:by|with|using|from) (?:(?:\w+ )?(?:` + pageTools + `)\b|(?:[^\s>]+\s+){1,4}v?\d{1,4}\.\d{1,3}(?:\.\d{1,3})*(?:[^\w.]|\.\s|$))`

// A comment or generator tag near the top names the program that wrote the page.
var generatorNote = regexp.MustCompile(`(?i)<meta\s+name=["']?generator["']?|<!--[^>]*\b(?:(?:auto(?:matically)?[- ]?)?generated (?:by|with|using|from) |` + signedTool + `)`)
var footerNote = regexp.MustCompile(`(?i)\bgenerated (?:by|with|using) (?:<[^<>]+>\s*)*(?:` + documentationTools + `)\b`)

// Icon generators sign the tags they add to a page that somebody else writes.
var iconNote = regexp.MustCompile(`(?i)icon`)

// A bundler puts the hash of a file's content in its name, and rewrites the page that loads it on every build.
// Other sites' addresses hold ids too, so only the project's own files count.
var hashedAsset = regexp.MustCompile(`(?i)<(?:script|link)\b[^<>]*\s(?:src|href)=["']?/?[^/"'<>\s:][^"'<>\s:]*[-.]([0-9a-f]{8,})(?:\.min)?(?:\.chunk)?\.(?:js|css)\b`)

// A generator that writes a template or a content file marks it in that language's comment or in the front matter. The
// words must be about the whole file and stand at its start, since a comment further down can mean one block. They do
// not reach past the end of the comment or into markup.
var generatedFileNotice = regexp.MustCompile(`(?i)^\s*(?:<!--|\{#|\{\{!-*|<%(?:#|--)|\{%\s*comment\s*%\}|---[ \t]*\r?\n)[^\n<>}]*?\bthis (?:(?:page|file|document) is (?:an )?auto(?:matically)?[- ]?generated|is an auto(?:matically)?[- ]?generated (?:page|file|document))\b[^\n<>}]*\bdo not (?:edit|modify)\b`)

// The folder of a released third-party package carries the library's name and its version.
var releasedFolder = regexp.MustCompile(`(?i)^([a-z][\w.]*)[-_.]v?\d+\.\d+(?:\.\d+)?$`)

// These name a release of the project itself, such as docs/v-2.0.
var ownReleaseName = regexp.MustCompile(`(?i)^(?:v|ver|versions?|releases?|docs?|documentation|manual|guide|help|api|spec|schema|site|web|website|app|demo|build)[\d._]*$`)

// A jQuery plugin is called jquery.name. With a hyphen the folder can be the project's own work, so only a folder for
// downloaded code settles it.
var jqueryPluginPath = regexp.MustCompile(`(?i)(?:^|/)(?:(?:[_.]*(?:vendors?|vendored|third[-_]?party|3rd[-_]?party|externals?|bower_components|libs?|plugins?))/(?:[^/]+/)*jquery[._-]|(?:js|javascripts?|scripts)/(?:[^/]+/)*jquery\.)[\w.-]+/`)

var distributionPath = regexp.MustCompile(`(?i)(?:^|/)dist/(?:[^/]+/)*[^/]+\.html?$`)

// Documentation generators that sign nothing are known by markup only their default layouts write: protoc-gen-doc for
// Protocol Buffers and graphql-docs for GraphQL schemas. Every part has to be there.
var generatedDocumentationLayouts = [][]string{
	{`<title>Protocol Documentation</title>`, `class="file-heading"`, `id="scalar-value-types"`},
	{`<div id="sidebar">`, `<ul class="menu-root">`, `<div id="mobile-header">`, `<a class="menu-button" onclick="document.body.classList.toggle('sidebar-open')">`},
}

// A custom template of these generators has the same layout and is the source to change, so it is not output.
var generatorTemplateAction = regexp.MustCompile(`<%|\{\{-?\s*(?:range\b|end\b|template\b|\.[A-Z])`)

func generatedDocumentationReason(document *template.MarkupDocument) string {
	for _, layout := range generatedDocumentationLayouts {
		if !slices.ContainsFunc(layout, func(part string) bool { return !strings.Contains(document.Text, part) }) && !generatorTemplateAction.MatchString(document.Text) {
			return "This page has the layout an API documentation generator writes. Change the generator's source or template instead."
		}
	}
	return ""
}

// writtenByToolReason says why the page is output or a third-party copy, whose markup is fixed elsewhere, or "".
func writtenByToolReason(document *template.MarkupDocument, scopedPath string) string {
	if !document.StandaloneHtml || !plainHtmlFile.Test(document.File) {
		return ""
	}
	text := document.Text
	switch {
	case distributionPath.MatchString(scopedPath):
		return "This page is in a distribution folder, which a build or a third-party release fills. Change its source instead."
	case inReleasedPackage(scopedPath):
		return "This page belongs to a released third-party package copied into the project."
	// Icon font demos have a check of their own, which knows an edited copy from the original.
	case strings.Contains(text, "IcoMoon"):
		return ""
	case notesPageGenerator(text[:min(generatorHeaderBytes, len(text))]) || footerNote.MatchString(text):
		return "The page names the tool that generated it. Change the generator or its template instead."
	case generatedFileNotice.MatchString(text[:min(generatorHeaderBytes, len(text))]):
		return "A notice at the top says this file is generated and must not be edited. Change its source instead."
	case loadsHashedAsset(text):
		return "The page loads files named by their content hash, so a build wrote it. Change the source page instead."
	// Pages with embedded images have long lines too.
	case strings.Contains(text, "<script") && !strings.Contains(text, ";base64,") && len(text) > minimumMinifiedLength && len(text)/(strings.Count(text, "\n")+1) > minifiedLineBytes:
		return "The page is minified, so it is probably build output. Change the source page instead."
	}
	return ""
}

func notesPageGenerator(header string) bool {
	return slices.ContainsFunc(generatorNote.FindAllStringIndex(header, -1), func(note []int) bool {
		comment, _, _ := strings.Cut(header[note[0]:], ">")
		return !iconNote.MatchString(comment)
	})
}

func inReleasedPackage(scopedPath string) bool {
	return jqueryPluginPath.MatchString(scopedPath) || slices.ContainsFunc(strings.Split(scopedPath, "/"), func(folder string) bool {
		release := releasedFolder.FindStringSubmatch(folder)
		return release != nil && !ownReleaseName.MatchString(release[1])
	})
}

// loadsHashedAsset leaves out names with only digits, which are dates or version numbers.
func loadsHashedAsset(text string) bool {
	return slices.ContainsFunc(hashedAsset.FindAllStringSubmatch(text, -1), func(asset []string) bool {
		return strings.ContainsAny(strings.ToLower(asset[1]), "abcdef")
	})
}
