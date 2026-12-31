package source

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocustemplate"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const markupSpace = `[\t\n\f\r ]`

var (
	// quotedContent is the sticky /content…/diy pattern, anchored at the attribute.
	quotedContent = regexp.MustCompile(`^` + asciiFold("content") + markupSpace + `*=` + markupSpace +
		`*(?:"([^"]*)"|'([^']*)')`)
	viewportDirective = regexp.MustCompile(`^(` + markupSpace + `*)([a-zA-Z][a-zA-Z0-9-]*)` + markupSpace + `*=` +
		markupSpace + `*([a-zA-Z0-9.+-]+)(` + markupSpace + `*)$`)
)

type span struct{ start, end int }

type viewportEdit struct {
	offset int
	edit   span
}

func uniqueViewport(roots []*template.MarkupElement) *template.MarkupElement {
	var viewport *template.MarkupElement
	for _, element := range template.WalkElements(roots) {
		if element.TagName != "meta" {
			continue
		}
		names := attributesNamed(element, "name")
		for _, name := range names {
			if name.Value.Kind == template.MarkupValueDynamic || strings.Contains(name.Value.Text, "&") {
				return nil
			}
		}
		if element.HasSpreadAttributes {
			return nil
		}
		isViewport := false
		for _, name := range names {
			if name.Value.Kind == template.MarkupValueStatic && jskit.ToLowerCase(jskit.Trim(name.Value.Text)) == "viewport" {
				isViewport = true
				break
			}
		}
		if !isViewport {
			continue
		}
		if viewport != nil || len(names) != 1 {
			return nil
		}
		viewport = element
	}
	return viewport
}

// removalSpan finds the user-scalable directive to remove from a content value that starts at byte offset start.
func removalSpan(content string, start int) (span, bool) {
	parts := strings.Split(content, ",")
	if len(parts) < 2 {
		return span{}, false
	}
	names := map[string]bool{}
	offset := start
	var removal span
	found := false
	for _, part := range parts {
		match := viewportDirective.FindStringSubmatch(part)
		if match == nil {
			return span{}, false
		}
		before, name, value, after := match[1], match[2], match[3], match[4]
		normalizedName := strings.ToLower(name)
		if names[normalizedName] || normalizedName == "maximum-scale" {
			return span{}, false
		}
		names[normalizedName] = true
		if normalizedName != "user-scalable" {
			offset += len(part) + 1
			continue
		}
		if strings.ToLower(value) != "no" && value != "0" {
			return span{}, false
		}
		if offset == start {
			following := viewportDirective.FindStringSubmatch(parts[1])
			if following == nil {
				return span{}, false
			}
			removal = span{start + len(before), start + len(part) + 1 + len(following[1])}
		} else {
			end := offset + len(part)
			if end == start+len(content) {
				end -= len(after)
			}
			removal = span{offset - 1, end}
		}
		found = true
		offset += len(part) + 1
	}
	return removal, found
}

func inDocumentHead(viewport *template.MarkupElement, roots []*template.MarkupElement) bool {
	documentElements := roots
	for _, root := range roots {
		if root.TagName == "html" {
			documentElements = root.Children
			break
		}
	}
	if slices.Contains(documentElements, viewport) {
		return true
	}
	for _, element := range documentElements {
		if element.TagName == "head" && slices.Contains(element.Children, viewport) {
			return true
		}
	}
	return false
}

func indexViewportEdit(fileSystem vfs.FS, entry *sitefix.File) *viewportEdit {
	if isAngularTemplate(fileSystem, entry.Absolute) || template.ServerTemplateMarker.Test(entry.Text) {
		return nil
	}
	roots := template.TemplateDocument(entry.Name, entry.Text, template.DialectHTML, nil).Roots
	viewport := uniqueViewport(roots)
	if viewport == nil || !inDocumentHead(viewport, roots) {
		return nil
	}
	contents := attributesNamed(viewport, "content")
	if len(contents) != 1 || contents[0].Value.Kind != template.MarkupValueStatic {
		return nil
	}
	offset, ok := lineOffset(entry, viewport.Line, viewport.Column)
	if !ok {
		return nil
	}
	tagEnd := coreautofocustemplate.OpeningTagEnd(entry.Text, offset)
	if tagEnd == -1 {
		return nil
	}
	contentOffset, ok := lineOffset(entry, contents[0].Line, contents[0].Column)
	if !ok || contentOffset < 0 || contentOffset > len(entry.Text) {
		return nil
	}
	indices := quotedContent.FindStringSubmatchIndex(entry.Text[contentOffset:])
	if indices == nil {
		return nil
	}
	group := span{indices[2], indices[3]}
	if group.start < 0 {
		group = span{indices[4], indices[5]}
	}
	group = span{contentOffset + group.start, contentOffset + group.end}
	if group.end >= tagEnd {
		return nil
	}
	edit, ok := removalSpan(entry.Text[group.start:group.end], group.start)
	if !ok {
		return nil
	}
	return &viewportEdit{offset: offset, edit: edit}
}

func viewportZoom(fileSystem vfs.FS) sitefix.Builder {
	edits := &fileIndex[*viewportEdit]{build: func(entry *sitefix.File) *viewportEdit {
		return indexViewportEdit(fileSystem, entry)
	}}
	return func(input sitefix.Input) *sitefix.Result {
		file, _ := input.Finding.Get("file").(string)
		line, _ := input.Finding.Int("line")
		column, _ := input.Finding.Int("column")
		if file == "" || line == 0 || column == 0 || !htmlFile.Test(file) || input.File == nil {
			return nil
		}
		match := edits.of(input.File)
		if match == nil {
			return nil
		}
		if offset, ok := lineOffset(input.File, line, column); !ok || offset != match.offset {
			return nil
		}
		return &sitefix.Result{
			Edits:          []sitefix.Edit{{Start: match.edit.start, End: match.edit.end}},
			Note:           "Review zoom behavior on mobile after removing the viewport restriction.",
			RequiresReview: true,
		}
	}
}
