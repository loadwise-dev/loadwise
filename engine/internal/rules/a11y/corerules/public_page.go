package corerules

import (
	"maps"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const (
	drawioPageReason   = "This page ships with the draw.io web app, copied into a folder the project serves as it is. Check draw.io before editing the copy."
	cordovaPageReason  = "This is the unchanged starter page of Apache Cordova. Check whether the app opens it before editing it."
	materialPageReason = "This markup comes from a partial of the MkDocs Material theme, whose author's notice the file keeps. Check the theme before editing the copy."
	designExportReason = "Claude Design exported this page and its runtime. Change the design and export it again instead."
	skillViewerReason  = "This is the review page of the skill-creator skill, which Anthropic publishes. Check the skill before editing the copy."
	capturedPageReason = "This page under a documentation or test folder asks for scripts, styles and server pages the project does not hold, so it looks saved from another site. Check whether the project serves it."
)

type publicPageKey struct{}

// publicPageReason says which public page or tool output this finding sits in, or "".
func publicPageReason(context *RuleContext, result *rule.Finding) string {
	document := context.Document
	if isUnchangedThemeTag(context, result) {
		return materialPageReason
	}
	if isSkillReviewTag(context, result) {
		return skillViewerReason
	}
	reason := document.Memo(publicPageKey{}, func() any { return publicDocumentReason(context) }).(string)
	if reason == cordovaPageReason && result.RuleID() == "a11y-viewport-zoom-disabled" && !strings.Contains(reportedTag(document, result), cordovaZoom) {
		return ""
	}
	return reason
}

func reportedTag(document *template.MarkupDocument, result *rule.Finding) string {
	tag, _, _ := strings.Cut(template.TextFrom(document, result.Line(), result.Column()), ">")
	return tag
}

func publicDocumentReason(context *RuleContext) string {
	document := context.Document
	if !document.StandaloneHtml || !plainHtmlFile.Test(document.File) {
		return ""
	}
	if isCordovaStarter(document) {
		return cordovaPageReason
	}
	if isOfficeFunctionFile(document) {
		return officeFunctionReason
	}
	if context.FileSystem == nil || !isAbsolutePath(document.File) {
		return ""
	}
	switch {
	case isHandoffBundlePage(context):
		return handoffBundleReason
	case isDrawioCopyPage(context):
		return drawioPageReason
	case isDesignExport(context):
		return designExportReason
	case isCapturedPage(context):
		return capturedPageReason
	}
	return ""
}

const cordovaZoom = `content="user-scalable=no, initial-scale=1, maximum-scale=1, minimum-scale=1, width=device-width`

// What the body of the starter holds. A team that builds on it adds markup or scripts of its own.
var cordovaBody = map[string]int{"h1": 1, "div": 2, "p": 2, "script": 2}
var cordovaScripts = []string{"cordova.js", "js/index.js"}

func isCordovaStarter(document *template.MarkupDocument) bool {
	for _, mark := range []string{"Licensed to the Apache Software Foundation", "<title>Hello World</title>", "<h1>Apache Cordova</h1>", "Device is Ready"} {
		if !strings.Contains(document.Text, mark) {
			return false
		}
	}
	counts := map[string]int{}
	for _, element := range template.WalkElements(document.Roots) {
		switch element.TagName {
		case "html", "head", "meta", "link", "title", "body":
			continue
		case "script":
			if source, _ := template.StaticAttributeText(element, "src"); !slices.Contains(cordovaScripts, source) {
				return false
			}
		}
		counts[element.TagName]++
	}
	return maps.Equal(counts, cordovaBody)
}

var materialNotice = regexp.MustCompile(`^\s*<!--\s*Copyright \(c\) \d{4}(?:-\d{4})? Martin Donath\b`)
var themePackage = regexp.MustCompile(`"name"\s*:\s*"mkdocs-material"`)

var themeSetting = regexp.MustCompile(`\{\{[^}]*\bconfig\.(?:theme\.|site_|repo_)`)
var classList = regexp.MustCompile(`\bclass="([^"]*)"`)

// The overridden partials of a theme are made to be edited, so only a tag that still reads the theme's own settings and
// carries no class of the team counts. A site keeps its additions under config.extra.
func isUnchangedThemeTag(context *RuleContext, result *rule.Finding) bool {
	document := context.Document
	if !materialNotice.MatchString(document.Text) {
		return false
	}
	tag := reportedTag(document, result)
	if !themeSetting.MatchString(tag) {
		return false
	}
	if classes := classList.FindStringSubmatch(tag); classes != nil &&
		slices.ContainsFunc(strings.Fields(classes[1]), func(class string) bool { return !strings.HasPrefix(class, "md-") }) {
		return false
	}
	root := projectRoot(context)
	return root != "" && !themePackage.MatchString(sharedmisc.ReadDistributionMetadata(context.FileSystem, tspath.CombinePaths(root, "package.json")))
}

// The pages of the draw.io web app, each with text that a team's own page of the same name does not hold.
var drawioPages = map[string]string{
	"index.html":        "<title>Flowchart Maker",
	"teams.html":        "<title>Flowchart Maker",
	"open.html":         "<title>Open Diagram</title>",
	"clear.html":        "<title>Clear diagrams.net Cache</title>",
	"export3.html":      "mxgraph",
	"vsdxImporter.html": "<title>VSDX Importer</title>",
	"onedrive3.html":    "window.opener.onOneDriveCallback",
	"dropbox.html":      "window.opener.onDropboxCallback",
	"github.html":       "window.opener.onGitHubCallback",
	"gitlab.html":       "window.opener.onGitLabCallback",
}

// The draw.io repository keeps its web app under src/main/webapp; a project that only serves it puts it under a folder
// such as static or public.
func isDrawioCopyPage(context *RuleContext) bool {
	file := tspath.NormalizePath(context.Document.File)
	mark, known := drawioPages[tspath.GetBaseFileName(file)]
	if !known || !strings.Contains(context.Document.Text, mark) {
		return false
	}
	folder := tspath.GetDirectoryPath(file)
	relative, inside := strings.CutPrefix(folder, projectRoot(context)+"/")
	return inside && slices.ContainsFunc(strings.Split(relative, "/"), servedFolder.MatchString) &&
		context.FileSystem.FileExists(folder+"/js/diagramly/EditorUi.js")
}

func isDesignExport(context *RuleContext) bool {
	file := tspath.NormalizePath(context.Document.File)
	if !strings.HasSuffix(file, ".dc.html") || !strings.Contains(context.Document.Text, "<x-dc>") ||
		!strings.Contains(context.Document.Text, `src="./support.js"`) {
		return false
	}
	runtime := licenceHead(context.FileSystem, tspath.GetDirectoryPath(file)+"/support.js")
	return strings.HasPrefix(runtime, "// GENERATED from dc-runtime/")
}

// The two controls that the published viewer writes as plain elements.
var skillViewerTags = []string{`<div class="grades-toggle" onclick="togglePrevOutputs()"`, `<div class="grades-toggle" onclick="toggleGrades()"`}

// The repositories in which Anthropic maintains the skill name themselves here.
var skillPublisher = regexp.MustCompile(`"name"\s*:\s*"(?:anthropic-agent-skills|claude-plugins-official)"`)

func isSkillReviewTag(context *RuleContext, result *rule.Finding) bool {
	file := tspath.NormalizePath(context.Document.File)
	if !strings.HasSuffix(file, "/skill-creator/eval-viewer/viewer.html") || !slices.Contains(skillViewerTags, reportedTag(context.Document, result)) {
		return false
	}
	root := projectRoot(context)
	return root != "" && context.FileSystem.FileExists(tspath.GetDirectoryPath(file)+"/generate_review.py") &&
		!skillPublisher.MatchString(sharedmisc.ReadDistributionMetadata(context.FileSystem, tspath.CombinePaths(root, ".claude-plugin/marketplace.json")))
}

var capturedFolder = regexp.MustCompile(`(?i)(?:^|/)(?:docs|tests?|test_assets|testdata|test_data|fixtures?|__fixtures__)/`)

// A build or a checkout step fills these, and a page that climbs out of its folder was written for this layout, so
// their absence says nothing about where a page came from.
var builtReference = regexp.MustCompile(`(?i)(?:^|/)(?:dist|build|out|target|node_modules|bundle|assets)/|(?:^|/)\.\./|\.(?:ts|tsx|jsx)$`)

// Where a server looks for the files a page asks for from its root.
var servingFolders = []string{"", "/public", "/static", "/web", "/www", "/webroot", "/wwwroot", "/htdocs", "/public_html", "/html", "/app", "/src", "/src/main/webapp", "/src/main/resources/static"}

// A page of this site that a server program answers, as "/account.php?action=login".
var serverPage = regexp.MustCompile(`["'](/?(?:[\w.-]+/)*[\w-]+\.(?:php|pl|cgi|aspx?|jsp|cfm))["'?#]`)

const minimumMissingReferences = 2

// isCapturedPage tells a page saved from another site: it asks for several local files and for pages of a server program,
// and the project holds none. Missing files alone also mean styles and scripts that a build writes.
func isCapturedPage(context *RuleContext) bool {
	root := projectRoot(context)
	file := tspath.NormalizePath(context.Document.File)
	relative, inside := strings.CutPrefix(file, root+"/")
	if root == "" || !inside || !capturedFolder.MatchString(relative) || template.ServerTemplateMarker.Test(context.Document.Text) {
		return false
	}
	serverPages := serverPage.FindAllStringSubmatch(context.Document.Text, -1)
	references := localReferences(context.Document)
	if len(serverPages) == 0 || len(references) < minimumMissingReferences || slices.ContainsFunc(references, builtReference.MatchString) {
		return false
	}
	for _, page := range serverPages {
		references = append(references, page[1])
	}
	slices.Sort(references)
	folders := siteFolders(context, root, tspath.GetDirectoryPath(file))
	return !slices.ContainsFunc(slices.Compact(references), func(reference string) bool { return holdsReference(context, folders, reference) })
}

// siteFolders are the page's folder, every folder above it and the top folders of the project: a server can start at any.
func siteFolders(context *RuleContext, root, folder string) []string {
	folders := []string{}
	for current := folder; current == root || strings.HasPrefix(current, root+"/"); current = tspath.GetDirectoryPath(current) {
		folders = append(folders, current)
	}
	for _, name := range context.FileSystem.GetAccessibleEntries(root).Directories {
		folders = append(folders, root+"/"+name)
	}
	return folders
}

// localReferences are the scripts and stylesheets a page loads from its own site.
func localReferences(document *template.MarkupDocument) []string {
	references := []string{}
	for _, element := range template.WalkElements(document.Roots) {
		attribute := ""
		switch element.TagName {
		case "base":
			// It moves every reference to a place this check does not follow.
			return nil
		case "script":
			if template.IsStaticValue(element, "type", "module") {
				return nil
			}
			attribute = "src"
		case "link":
			if !template.IsStaticValue(element, "rel", "stylesheet") {
				continue
			}
			attribute = "href"
		default:
			continue
		}
		value, _ := template.StaticAttributeText(element, attribute)
		value, _, _ = strings.Cut(value, "?")
		value, _, _ = strings.Cut(value, "#")
		if value == "" || strings.Contains(value, ":") || strings.HasPrefix(value, "//") || strings.ContainsAny(value, "{}<>$%") {
			continue
		}
		references = append(references, value)
	}
	return references
}

func holdsReference(context *RuleContext, folders []string, reference string) bool {
	return slices.ContainsFunc(folders, func(folder string) bool {
		return slices.ContainsFunc(servingFolders, func(served string) bool {
			return context.FileSystem.FileExists(tspath.NormalizePath(folder + served + "/" + strings.TrimPrefix(reference, "/")))
		})
	})
}
