package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type savedFixtureKey struct{}

const exportHeaderBytes = 2048

// Word formatting can be pasted into an authored page. Require the page
// stylesheet and a single exported section inside a language-tagged body.
func isWordExport(document *template.MarkupDocument) bool {
	if !strings.Contains(document.Text[:min(exportHeaderBytes, len(document.Text))], ".MsoNormal") ||
		!strings.Contains(document.Text, "@page WordSection1") || !strings.Contains(document.Text, "div.WordSection1") {
		return false
	}
	taggedSection := false
	for _, element := range template.WalkElements(document.Roots) {
		switch element.TagName {
		case "script", "button", "input", "form", "select", "textarea", "iframe":
			return false
		case "body":
			lang, _ := template.StaticAttributeText(element, "lang")
			taggedSection = template.WellFormedLanguageTag(lang) && len(element.Children) == 1 &&
				element.Children[0].TagName == "div" && template.IsStaticValue(element.Children[0], "class", "wordsection1")
		}
	}
	return taggedSection
}

type notebookDemoKey struct{}

func notebookCell(element *template.MarkupElement) bool {
	return element.TagName == "marimo-island" && template.HasAttribute(element, "data-app-id") &&
		template.HasAttribute(element, "data-cell-id") && template.HasAttribute(element, "data-reactive")
}

// A page can embed individual notebook cells alongside authored content.
// Only identify exported demos with a runtime and serialized source cells.
func isNotebookDemo(document *template.MarkupDocument) bool {
	if !strings.Contains(document.File, "demo") {
		return false
	}
	return document.Memo(notebookDemoKey{}, func() any {
		file := tspath.NormalizeSlashes(document.File)
		switch tspath.GetBaseFileName(tspath.GetDirectoryPath(file)) {
		case "demo", "demos", "__demo__":
		default:
			return false
		}
		if publishedPagePath.MatchString(file) || !strings.Contains(document.Text[:min(exportHeaderBytes, len(document.Text))], "/@marimo-team/islands@") {
			return false
		}
		var loader, shell, source bool
		for _, element := range template.WalkElements(document.Roots) {
			switch element.TagName {
			case "body":
				shell = len(element.Children) > 0 && notebookCell(element.Children[0])
			case "script":
				src, _ := template.StaticAttributeText(element, "src")
				loader = loader || strings.Contains(src, "/@marimo-team/islands@") && strings.HasSuffix(src, "/dist/main.js")
			case "marimo-island":
				if !notebookCell(element) {
					continue
				}
				for _, child := range element.Children {
					if child.TagName == "marimo-cell-code" && template.HasAttribute(child, "hidden") {
						source = true
					}
				}
			}
		}
		return loader && shell && source
	}).(bool)
}

// Plots can be exported inside an authored page. Only contextualize the
// page language when the body consists entirely of exported cells. The
// element model omits direct text, so check the gaps between cells too.
func notebookOnlyBody(document *template.MarkupDocument, html *template.MarkupElement) bool {
	_, remaining, found := strings.Cut(document.Text, "<body>")
	if !found {
		return false
	}
	for _, body := range html.Children {
		if body.TagName != "body" {
			continue
		}
		for _, cell := range body.Children {
			if !notebookCell(cell) || !strings.HasPrefix(strings.TrimLeft(remaining, " \t\r\n"), "<marimo-island") {
				return false
			}
			_, remaining, found = strings.Cut(remaining, "</marimo-island>")
			if !found {
				return false
			}
		}
		return len(body.Children) > 0 && strings.HasPrefix(strings.TrimSpace(remaining), "</body>")
	}
	return false
}

func isNotebookPlot(document *template.MarkupDocument, element *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	if !document.StandaloneHtml || len(ancestors) < 2 || ancestors[len(ancestors)-1].TagName != "marimo-cell-output" {
		return false
	}
	cell := ancestors[len(ancestors)-2]
	src, _ := template.StaticAttributeText(element, "src")
	return notebookCell(cell) &&
		strings.HasPrefix(src, "data:image/png;base64,") && isNotebookDemo(document)
}

var publishedPagePath = regexp.MustCompile(`(?i)(?:^|/)(?:public|static|wwwroot|www|pages|routes)/`)
var bundledPluginPath = regexp.MustCompile(`(?:^|/)(?:public|static|wwwroot|www)/(?:[^/]+/)+plugins/[^/]+/(.+)$`)
var pluginNotice = regexp.MustCompile(`(?is)^\s*(?:<!doctype\s[^>]*>\s*)?<!--\s*copyright\b.*\blicen[cs](?:e|ing)\b`)
var generatedEmailPath = regexp.MustCompile(`(?i)(?:^|/)generated[-_]html/[^/]+$`)
var mjmlColumn = regexp.MustCompile(`^mj-column-(?:per|px)-\d+(?:-\d+)?\s+mj-outlook-group-fix$`)
var fixtureTestFile = regexp.MustCompile(`\.(?:test|spec)\.[cm]?[jt]s$`)
var fixtureRead = regexp.MustCompile(`\breadFileSync\s*\(\s*(?:path\.)?join\s*\(\s*__dirname\s*,\s*['"]([^'"]+)['"]\s*,\s*(?:\w+\.)?file\s*\)`)

var samplePath = regexp.MustCompile(`(?i)(?:^|/)scripts?/(?:data|resources|samples)/[^/]+$`)
var sampleTitle = regexp.MustCompile(`(?i)\b(?:tests?|samples?|sampler|demo)\b`)
var attribution = regexp.MustCompile(`(?i)^<p>\s*(?:adapted|translated|original(?:ly)?|reproduced)\s+(?:by|from)\b`)
var scriptFile = regexp.MustCompile(`\.[cm]?[jt]s$`)
var testPurpose = regexp.MustCompile(`(?i)\b(?:tests?|testing|demo)\b`)
var sampleRead = regexp.MustCompile(`^(?:const|var|let)\s+\w+\s*=\s*(?:fs\.)?readFileSync\s*\(\s*(?:path\.)?join\s*\(\s*__dirname\s*,\s*['"](?:\./)?([^/'"]+)/([^/'"]+\.html?)['"]\s*\)`)

func savedHtmlFixtureReason(fileSystem vfs.FS, document *template.MarkupDocument, scopedPath string) string {
	if !document.StandaloneHtml || fileSystem == nil || !isAbsolutePath(document.File) || !strings.Contains(scopedPath, "/") {
		return ""
	}
	return document.Memo(savedFixtureKey{}, func() any {
		if publishedPagePath.MatchString(scopedPath) {
			if strings.Contains(scopedPath, "/plugins/") && bundledPluginPage(fileSystem, document, scopedPath) {
				return "This page appears to ship with a third-party plugin. Check the upstream package before editing the bundled HTML."
			}
			return ""
		}
		if strings.HasSuffix(scopedPath, "/demo.html") && generatedIconDemo(document) {
			return "This appears to be an IcoMoon font preview. Check whether the generated demo is served to users."
		}
		if strings.Contains(scopedPath, "/_asset_sources/") && isSingleArtwork(document) {
			return "This fixed-size artwork appears to be an image source. Check whether users also view the HTML itself."
		}
		// Hand-authored emails can use Outlook fixes, too. Require the output
		// directory, MJML stylesheet and an actual generated column together.
		if generatedEmailPath.MatchString(scopedPath) && strings.Contains(document.Text, ".mj-outlook-group-fix") {
			for _, element := range template.WalkElements(document.Roots) {
				if element.TagName != "div" {
					continue
				}
				classes, _ := template.StaticAttributeText(element, "class")
				if mjmlColumn.MatchString(classes) {
					return "This looks like generated email HTML. Check the source MJML template before editing the compiled output."
				}
			}
		}
		file := tspath.NormalizePath(document.File)
		folder := tspath.GetDirectoryPath(file)
		directory := tspath.GetDirectoryPath(folder)
		// A downloaded page can still be published. Require a test reading it too.
		if strings.Contains(document.Text, "_files/") && hasSavedAsset(document) &&
			testReadsPage(fileSystem, directory, tspath.GetBaseFileName(folder), tspath.GetBaseFileName(file)) {
			return "A test reads this saved page as input. Verify whether it is also served to users."
		}
		if samplePath.MatchString(scopedPath) && creditedSample(document) && testReadsHtmlSample(fileSystem, directory, folder) {
			return "A test script reads HTML from this sample directory. Check whether this page is also served to users."
		}
		return ""
	}).(string)
}

func isSingleArtwork(document *template.MarkupDocument) bool {
	if !fixedArtwork.MatchString(document.Text) || interactiveArtwork.MatchString(document.Text) {
		return false
	}
	// The pattern allows nested divs. A second sibling could be ordinary page content.
	for _, element := range template.WalkElements(document.Roots) {
		if element.TagName == "body" {
			return len(element.Children) == 2 && element.Children[0].TagName == "div" && element.Children[1].TagName == "script"
		}
	}
	return false
}

// Require a single fixed-pixel stage, only presentation elements, and a
// local drawing script. Nothing outside the stage should be visible.
var fixedArtwork = regexp.MustCompile(`^\s*<!doctype html>\s*<html>\s*<head>\s*(?:<meta [^<>]+>\s*)*<link rel="stylesheet" href="[\w.-]+\.css">\s*(?:<style>[^<>]*</style>\s*)?</head>\s*` +
	`<body>\s*<div class="stage\s*" style="width:\d+px;height:\d+px">(?:[^<]|</?(?:div|img|span)\b[^<>]*>)*</div>\s*<script src="[\w.-]+\.js"></script>\s*</body>\s*</html>\s*$`)
var interactiveArtwork = regexp.MustCompile(`(?i)\s(?:contenteditable\b|(?:role|tabindex|on\w+)\s*=)`)

// An application can use the exported font too. Require the demo's own
// metadata, assets and read-only glyph controls, without a custom form.
func generatedIconDemo(document *template.MarkupDocument) bool {
	if !strings.Contains(document.Text, "IcoMoon Demo") {
		return false
	}
	var title, description, style, script, ligature bool
	for _, element := range template.WalkElements(document.Roots) {
		switch element.TagName {
		case "title":
			title = element.StaticText != nil && *element.StaticText == "IcoMoon Demo"
		case "meta":
			if template.IsStaticValue(element, "name", "description") {
				description = template.IsStaticValue(element, "content", "an icon font generated by icomoon.io")
			}
		case "link":
			style = style || template.IsStaticValue(element, "href", "demo-files/demo.css")
		case "script":
			script = script || template.IsStaticValue(element, "src", "demo-files/demo.js")
		case "form", "select", "textarea", "button":
			return false
		case "input":
			if template.IsStaticValue(element, "id", "fontsize") && template.IsStaticValue(element, "type", "number") {
				continue
			}
			if !template.IsStaticValue(element, "type", "text") {
				return false
			}
			if template.IsStaticValue(element, "id", "testtext") {
				continue
			}
			if !template.HasAttribute(element, "readonly") {
				return false
			}
			class, _ := template.StaticAttributeText(element, "class")
			switch class {
			case "liga unitRight":
				ligature = true
			case "unit size1of2", "unitRight size1of2 talign-right":
				continue
			default:
				return false
			}
		}
	}
	return title && description && style && script && ligature
}

// Public pages can be application code. Require a leading license notice,
// a separately licensed plugin and the enclosing library's distribution script.
func bundledPluginPage(fileSystem vfs.FS, document *template.MarkupDocument, scopedPath string) bool {
	match := bundledPluginPath.FindStringSubmatch(scopedPath)
	if match == nil {
		return false
	}
	notice, _, closed := strings.Cut(document.Text, "-->")
	if !closed || !pluginNotice.MatchString(notice) {
		return false
	}
	plugin, ok := strings.CutSuffix(tspath.NormalizePath(document.File), "/"+match[1])
	if !ok {
		return false
	}
	library := tspath.GetDirectoryPath(tspath.GetDirectoryPath(plugin))
	return fileSystem.FileExists(tspath.CombinePaths(library, tspath.GetBaseFileName(library)+".js")) &&
		fileSystem.FileExists(tspath.CombinePaths(plugin, "plugin.js")) &&
		(fileSystem.FileExists(tspath.CombinePaths(plugin, "LICENSE.md")) || fileSystem.FileExists(tspath.CombinePaths(plugin, "LICENSE")))
}

func creditedSample(document *template.MarkupDocument) bool {
	var sample, credited, seenParagraph bool
	for _, element := range template.WalkElements(document.Roots) {
		switch element.TagName {
		case "title":
			sample = element.StaticText != nil && sampleTitle.MatchString(*element.StaticText)
		case "p":
			if !seenParagraph {
				credited = credited || attribution.MatchString(template.TextFrom(document, element.Line, element.Column))
				seenParagraph = true
			}
		case "blockquote":
			credited = credited || someElement(element.Children, func(child *template.MarkupElement) bool {
				href, ok := template.StaticAttributeText(child, "href")
				return child.TagName == "a" && ok && strings.HasPrefix(href, "mailto:")
			})
		}
		if sample && credited {
			return true
		}
	}
	return false
}

func testReadsHtmlSample(fileSystem vfs.FS, directory, folder string) bool {
	return hasFixtureReader(fileSystem, directory, scriptFile, func(name, source string) bool {
		if !strings.Contains(source, "readFileSync") || !strings.Contains(source, tspath.GetBaseFileName(folder)+"/") {
			return false
		}
		// Parse declarations so disabled examples and comments cannot establish a reader.
		parsed := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: tspath.Path(name)}, source, core.ScriptKindTS)
		if parsed == nil || len(parsed.Diagnostics()) != 0 || len(parsed.Statements.Nodes) == 0 ||
			!testPurpose.MatchString(source[:tsx.Start(parsed, parsed.Statements.Nodes[0])]) {
			return false
		}
		for _, statement := range parsed.Statements.Nodes {
			read := sampleRead.FindStringSubmatch(tsx.Text(parsed, statement))
			if read != nil && read[1] == tspath.GetBaseFileName(folder) && fileSystem.FileExists(tspath.CombinePaths(folder, read[2])) {
				return true
			}
		}
		return false
	})
}

func hasSavedAsset(document *template.MarkupDocument) bool {
	prefix := ""
	for _, element := range template.WalkElements(document.Roots) {
		if prefix == "" && element.TagName == "title" && element.StaticText != nil {
			if title := strings.TrimSpace(*element.StaticText); title != "" {
				prefix = "./" + title + "_files/"
			}
		}
		if prefix != "" {
			if source, ok := template.StaticAttributeText(element, "src"); ok && strings.HasPrefix(source, prefix) {
				return true
			}
		}
	}
	return false
}

const maxFixtureReaders = 50

func testReadsPage(fileSystem vfs.FS, directory, folder, file string) bool {
	return hasFixtureReader(fileSystem, directory, fixtureTestFile, func(_ string, source string) bool {
		if !strings.Contains(source, "'"+file+"'") && !strings.Contains(source, `"`+file+`"`) {
			return false
		}
		for _, read := range fixtureRead.FindAllStringSubmatch(source, -1) {
			if read[1] == folder {
				return true
			}
		}
		return false
	})
}

func hasFixtureReader(fileSystem vfs.FS, directory string, pattern *regexp.Regexp, matches func(name, source string) bool) bool {
	count := 0
	for _, name := range fileSystem.GetAccessibleEntries(directory).Files {
		if !pattern.MatchString(name) {
			continue
		}
		count++
		if count > maxFixtureReaders {
			break
		}
		path := tspath.CombinePaths(directory, name)
		source, err := system.ReadBoundedSource(fileSystem, path, "HTML fixture test")
		if err == nil && matches(path, source) {
			return true
		}
	}
	return false
}
