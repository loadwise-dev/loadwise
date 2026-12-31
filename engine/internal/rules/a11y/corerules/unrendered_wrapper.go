package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// Wicket and Facelets render only what stands inside these tags. The page around them is there for design tools.
var componentRegions = []string{"wicket:panel", "wicket:border", "wicket:extend", "ui:composition", "ui:component"}

// unrenderedWrapperReason says why browsers probably do not get the <html> tag of a template file as written, or "".
func unrenderedWrapperReason(html *template.MarkupElement, context *RuleContext) string {
	switch {
	// RSF templates name an element so that the server fills in its attributes.
	case template.MaySupplyName(html, "rsf:id"):
		return "The server decorates this <html> element when it renders the page. Check whether it sets lang there."
	case hasThymeleaf(html, "replace") || template.MaySupplyName(html, "layout:decorate") || template.MaySupplyName(html, "layout:decorator"):
		return "The layout this page names supplies the <html> element. Check the language there."
	case marksComponentRegion(context.Document):
		return "The server renders only the marked part of this template. Check the language of the pages that use it."
	case holdsOnlyFragments(html):
		return "This file seems to hold only fragments that other templates include. Check whether it is also shown as a page."
	case isPackageComment(context.FileSystem, context.Document.File):
		return "Javadoc reads this file for a package description and does not publish its <html> element."
	}
	return ""
}

type componentRegionKey struct{}

func marksComponentRegion(document *template.MarkupDocument) bool {
	return document.Memo(componentRegionKey{}, func() any {
		return slices.ContainsFunc(template.WalkElements(document.Roots), func(element *template.MarkupElement) bool {
			return slices.Contains(componentRegions, element.TagName)
		})
	}).(bool)
}

// isPackageComment: Javadoc reads the package.html beside the classes of a package.
func isPackageComment(fileSystem vfs.FS, file string) bool {
	path := tspath.NormalizePath(file)
	if tspath.GetBaseFileName(path) != "package.html" || fileSystem == nil || !isAbsolutePath(file) {
		return false
	}
	return slices.ContainsFunc(fileSystem.GetAccessibleEntries(tspath.GetDirectoryPath(path)).Files, func(name string) bool {
		return strings.HasSuffix(name, ".java")
	})
}

// Tags that only group or describe the fragments of a file.
var fragmentGroups = []string{"head", "body", "th:block"}
var headDetails = []string{"title", "meta", "link", "base"}

// holdsOnlyFragments: every element below <html> belongs to a named Thymeleaf fragment. A page that is shown itself can
// define fragments too, but has other content around them, or a title and a stylesheet of its own.
func holdsOnlyFragments(html *template.MarkupElement) bool {
	found, titled, styled := false, false, false
	var outside func(element *template.MarkupElement) bool
	outside = func(element *template.MarkupElement) bool {
		if hasThymeleaf(element, "fragment") {
			found = true
			return false
		}
		if slices.Contains(fragmentGroups, element.TagName) && !hasThymeleaf(element, "replace") {
			return slices.ContainsFunc(element.Children, outside)
		}
		titled = titled || element.TagName == "title"
		styled = styled || template.IsStaticValue(element, "rel", "stylesheet")
		return !slices.Contains(headDetails, element.TagName)
	}
	return !hasThymeleaf(html, "fragment") && !slices.ContainsFunc(html.Children, outside) && found && !(titled && styled)
}

// partsNameTheirLanguage: every part of the body carries a lang of its own, as a page with one text per language does.
func partsNameTheirLanguage(document *template.MarkupDocument) bool {
	if !strings.Contains(document.Text, "lang=") || hasTextInBody(document.Text) {
		return false
	}
	for _, element := range template.WalkElements(document.Roots) {
		if element.TagName != "body" {
			continue
		}
		named := 0
		for _, part := range element.Children {
			if part.TagName == "script" || part.TagName == "style" {
				continue
			}
			if !template.MaySupplyName(part, "lang") {
				return false
			}
			named++
		}
		return named > 0
	}
	return false
}

var voidTags = []string{"area", "br", "col", "embed", "hr", "img", "input", "link", "meta", "source", "track", "wbr"}
var openedTag = regexp.MustCompile(`^<([A-Za-z][\w:-]*)`)

// hasTextInBody is true for text that stands directly in the body, in none of its elements.
func hasTextInBody(text string) bool {
	visible := visibleMarkup(text)
	depth, end := 0, 0
	for _, tag := range markupTag.FindAllStringIndex(visible, -1) {
		if depth == 1 && len(wordsOf(visible[end:tag[0]])) > 0 {
			return true
		}
		end = tag[1]
		written := visible[tag[0]:tag[1]]
		opened := openedTag.FindStringSubmatch(written)
		if strings.HasPrefix(written, "</") {
			depth--
		} else if opened != nil && !strings.HasSuffix(written, "/>") && !slices.Contains(voidTags, strings.ToLower(opened[1])) {
			depth++
		}
	}
	return false
}
