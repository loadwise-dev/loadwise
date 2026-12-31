package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreproject"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// Publishers whose packages projects copy whole, with their sample pages. They sign those pages in a comment and the
// licence of the package. Frederico Caldeira Knabben signs the FCKeditor releases that came before CKSource.
const publisherRights = `\bcopyright\s*(?:\(c\)|©)?[\s\d.,–-]*(?:CKSource|Sencha Inc|Frederico Caldeira Knabben)\b`

var publisherNote = regexp.MustCompile(`(?i)^\s*(?:<!doctype[^>]*>\s*)?<!--[^>]*` + publisherRights)
var publisherLicence = regexp.MustCompile(`(?i)` + publisherRights)
var publisherOwnPackage = regexp.MustCompile(`(?i)"name"\s*:\s*"[^"]*(?:ckeditor|cksource|fckeditor|sencha)`)

const (
	publisherNoteReason    = "The comment at the top says a library publisher wrote this page. Check the library before editing the copy."
	publisherFolderReason  = "A licence in a folder above names a library publisher, so this page ships with that library. Check the library before editing the copy."
	foreignPackageReason   = "This page belongs to a separately licensed package whose composer.json names another vendor and other authors than the project's. Check the library before editing the copy."
	licenceHeadBytes       = 1024
	maxLicenceBytes        = 512 * 1024
	maxLibraryFolderLevels = 8
)

var licenceNames = []string{"LICENSE", "LICENSE.md", "LICENSE.txt"}

type copiedPageKey struct{}

var localPageEdit = regexp.MustCompile(`(?i)\b(?:adapted|modified|customi[sz]ed|patched|edited|changed|updated|forked|(?:our|local|manual)\s+(?:changes?|edits?|patch(?:es)?|modifications?))\b`)

// A template or adopted copy can keep the original tool's layout and credits.
func editablePageSource(text string) bool {
	if template.ServerTemplateMarker.Test(text) {
		return true
	}
	for {
		_, rest, found := strings.Cut(text, "<!--")
		if !found {
			return false
		}
		comment, after, closed := strings.Cut(rest, "-->")
		if !closed || localPageEdit.MatchString(comment) {
			return true
		}
		text = after
	}
}

// The project that serves a copied viewer chooses the language and the zoom of the page for its own visitors.
var pageSettingRules = map[string]bool{"a11y-html-missing-lang": true, "a11y-html-invalid-lang": true, "a11y-viewport-zoom-disabled": true}

const upstreamViewerZoomReason = "PDF.js ships its viewer page with this limit and gives it zoom buttons of its own, and this copy keeps that project's title and value."

const upstreamViewerZoom = `content="width=device-width, initial-scale=1, maximum-scale=1"`

// keepsViewerZoom is false for a viewer the project retitled or gave a setting of its own. A missing language stays
// reported, since nothing in the viewer makes up for it.
func keepsViewerZoom(document *template.MarkupDocument, result *rule.Finding) bool {
	if result.RuleID() != "a11y-viewport-zoom-disabled" {
		return false
	}
	// Only the reported tag counts: the upstream one may survive in a comment beside the project's own.
	tag, _, _ := strings.Cut(template.TextFrom(document, result.Line(), result.Column()), ">")
	return strings.Contains(document.Text, "<title>PDF.js viewer</title>") && strings.Contains(tag, upstreamViewerZoom)
}

// copiedPageReason says which other project wrote this page, or "".
func copiedPageReason(context *RuleContext) string {
	return context.Document.Memo(copiedPageKey{}, func() any { return copiedLibraryPageReason(context) }).(string)
}

func copiedLibraryPageReason(context *RuleContext) string {
	document := context.Document
	if !document.StandaloneHtml || !plainHtmlFile.Test(document.File) {
		return ""
	}
	if reason := generatedDocumentationReason(document); reason != "" {
		return reason
	}
	if mirroredHTML(document) {
		return "HTTrack marked both ends of this page as a mirror of the same URL. Check the original before editing this copy."
	}
	if publisherNote.MatchString(document.Text[:min(generatorHeaderBytes, len(document.Text))]) && !belongsToPublisher(context) {
		return publisherNoteReason
	}
	if context.FileSystem == nil || !isAbsolutePath(document.File) {
		return ""
	}
	root := projectRoot(context)
	if inPublisherFolder(context, root) && !publisherProject(context, root) && !belongsToPublisher(context) {
		return publisherFolderReason
	}
	if inVendoredLibrary(context, root) {
		return vendoredLibraryReason
	}
	read := func(name string) string { return sharedmisc.ReadDistributionMetadata(context.FileSystem, name) }
	relative, inside := strings.CutPrefix(tspath.NormalizePath(document.File), root+"/")
	if root != "" && inside && maintanalysis.ForeignPackageRoot(read, root, relative) != "" {
		return foreignPackageReason
	}
	return ""
}

// markCopiedPage gives the rules about controls the reason too: a copied page is not the project's to fix, whoever
// opens it.
func markCopiedPage(context *RuleContext, result *rule.Finding) {
	if result.String("contextualReason") != "" {
		return
	}
	if reason := copiedPageReason(context); reason != "" {
		result.Set("contextualReason", reason)
	} else if reason := publicPageReason(context, result); reason != "" {
		result.Set("contextualReason", reason)
	} else if typeDocThemeFinding(context.Document, result) {
		result.Set("contextualReason", "This markup matches the TypeDoc theme. Check the theme before editing the generated page.")
	} else if reason := copiedViewerReason(context.Document); reason != "" {
		if !pageSettingRules[result.RuleID()] {
			result.Set("contextualReason", reason)
		} else if keepsViewerZoom(context.Document, result) {
			result.Set("contextualReason", upstreamViewerZoomReason)
		}
	}
}

type projectRootKey struct{}

// projectRoot is the repository of the checked folder, or the checked folder itself outside a repository, so the folder
// the command was started in decides nothing. A page elsewhere has its own repository, "" when it is in none.
func projectRoot(context *RuleContext) string {
	return context.Document.Memo(projectRootKey{}, func() any {
		folder := tspath.GetDirectoryPath(system.AbsolutePath(context.FileSystem, context.Document.File))
		if !tspath.IsRootedDiskPath(folder) {
			return ""
		}
		if checked := strings.TrimSuffix(tspath.NormalizePath(system.CheckedDirectory(context.FileSystem)), "/"); checked != "" {
			root := checked
			if repository := coreproject.RepositoryRoot(context.FileSystem, checked, nil); repository != nil {
				root = *repository
			}
			if folder == root || strings.HasPrefix(folder, root+"/") {
				return root
			}
		}
		if repository := coreproject.RepositoryRoot(context.FileSystem, folder, nil); repository != nil {
			return *repository
		}
		return ""
	}).(string)
}

// inPublisherFolder looks for the publisher's licence in the folders between the page and the project root. The root
// itself is left out: there the licence belongs to the project.
func inPublisherFolder(context *RuleContext, root string) bool {
	if root == "" {
		return false
	}
	folder := tspath.GetDirectoryPath(tspath.NormalizePath(context.Document.File))
	for level := 0; level < maxLibraryFolderLevels && strings.HasPrefix(folder, root+"/"); level++ {
		for _, name := range licenceNames {
			if publisherLicence.MatchString(licenceHead(context.FileSystem, tspath.CombinePaths(folder, name))) {
				return true
			}
		}
		folder = tspath.GetDirectoryPath(folder)
	}
	return false
}

// licenceHead is the start of a licence file, where the publisher signs it. Editors ship their licence together with the
// full texts of several licences, larger than other metadata.
func licenceHead(fileSystem vfs.FS, name string) string {
	if info := fileSystem.Stat(name); info == nil || !info.Mode().IsRegular() || info.Size() > maxLicenceBytes {
		return ""
	}
	licence, _ := fileSystem.ReadFile(name)
	return licence[:min(licenceHeadBytes, len(licence))]
}

// publisherProject is the publisher's own repository, where its licence sits in the packages of a workspace too.
func publisherProject(context *RuleContext, root string) bool {
	manifest := sharedmisc.ReadDistributionMetadata(context.FileSystem, tspath.CombinePaths(root, "package.json"))
	return publisherOwnPackage.MatchString(manifest)
}

func belongsToPublisher(context *RuleContext) bool {
	if context.FileSystem == nil {
		return false
	}
	// A relative path would be read from the working directory, or upset an in-memory file system.
	folder := nearestPackage(context.FileSystem, context.Document.File)
	if folder == "" {
		return false
	}
	manifest, _ := context.FileSystem.ReadFile(tspath.CombinePaths(folder, "package.json"))
	return publisherOwnPackage.MatchString(manifest)
}
