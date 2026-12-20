package source

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocus"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocustemplate"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

var (
	// tabIndexLiteral is the sticky /tabindex…/diy pattern, anchored at the attribute. The unquoted value's lookahead
	// (?=[\t\n\f\r >]) is checked by hand: no shorter run of digits could satisfy it either.
	tabIndexLiteral = regexp.MustCompile(`^` + asciiFold("tabindex") + markupSpace + `*=` + markupSpace + `*(?:"` +
		markupSpace + `*(\+?[0-9]+)` + markupSpace + `*"|'` + markupSpace + `*(\+?[0-9]+)` + markupSpace +
		`*'|(\+?[0-9]+))`)
	stylesheet          = jsre.MustCompile(`(?:^|[\t\n\f\r ])stylesheet(?=$|[\t\n\f\r ])`, "i")
	uncertainContainers = jskit.NewSet("audio", "math", "noscript", "object", "svg", "video")
	managedAttributes   = jskit.NewSet("role", "aria-hidden", "aria-activedescendant", "contenteditable")
	maxSafeInteger      = 9007199254740991.0
)

func hasUncertainPageState(roots []*template.MarkupElement, entry *sitefix.File) bool {
	checkClosingSlash := strings.Contains(entry.Text, "/>")
	for _, element := range template.WalkElements(roots) {
		if element.TagName == "script" || element.TagName == "style" {
			return true
		}
		for _, attribute := range element.Attributes {
			if strings.HasPrefix(attribute.Name, "on") {
				return true
			}
		}
		if element.TagName == "link" {
			if relation, ok := template.StaticAttributeText(element, "rel"); ok && relation != "" &&
				(strings.Contains(relation, "&") || stylesheet.Test(relation)) {
				return true
			}
		}
		if checkClosingSlash && !template.VoidElements.Has(element.TagName) {
			offset, ok := lineOffset(entry, element.Line, element.Column)
			if !ok {
				return true
			}
			end := coreautofocustemplate.OpeningTagEnd(entry.Text, offset)
			if end == -1 || end >= 2 && entry.Text[end-2] == '/' {
				return true
			}
		}
	}
	return false
}

func focusMayBeManaged(element *template.MarkupElement) bool {
	if template.MayPreventTabFocus(element, nil) || element.IsConditional || uncertainContainers.Has(element.TagName) {
		return true
	}
	for _, attribute := range element.Attributes {
		if attribute.Value.Kind == template.MarkupValueDynamic || managedAttributes.Has(attribute.Name) {
			return true
		}
	}
	return false
}

func findTabIndexEdit(element *template.MarkupElement, entry *sitefix.File) (int, span, bool) {
	attributes := attributesNamed(element, "tabindex")
	if len(attributes) != 1 || !coreautofocus.TabbableControls[element.TagName] ||
		!coreautofocus.IsKnownTabStop(element, nil) {
		return 0, span{}, false
	}
	if kind, ok := template.StaticAttributeText(element, "type"); ok && strings.Contains(kind, "&") {
		return 0, span{}, false
	}
	line, column := attributes[0].Line, attributes[0].Column
	if line < 1 || line > len(entry.LineStarts) {
		return 0, span{}, false
	}
	lineStart := entry.LineStarts[line-1]
	lineEnd := len(entry.Text)
	if line < len(entry.LineStarts) {
		lineEnd = entry.LineStarts[line]
	}
	if lineEnd-lineStart > maxPreviewCharacters && jskit.Length(entry.Text[lineStart:lineEnd]) > maxPreviewCharacters {
		return 0, span{}, false
	}
	offset := sitefix.OffsetAt(entry, line, column)
	if offset < 0 || offset > len(entry.Text) {
		return 0, span{}, false
	}
	rest := entry.Text[offset:]
	indices := tabIndexLiteral.FindStringSubmatchIndex(rest)
	if indices == nil {
		return 0, span{}, false
	}
	var value span
	switch {
	case indices[2] >= 0:
		value = span{indices[2], indices[3]}
	case indices[4] >= 0:
		value = span{indices[4], indices[5]}
	default:
		value = span{indices[6], indices[7]}
		if value.end >= len(rest) || !strings.ContainsRune("\t\n\f\r >", rune(rest[value.end])) {
			return 0, span{}, false
		}
	}
	value = span{offset + value.start, offset + value.end}
	if value.end > lineEnd {
		return 0, span{}, false
	}
	number, err := strconv.ParseFloat(entry.Text[value.start:value.end], 64)
	if err != nil || number > maxSafeInteger || number <= 0 {
		return 0, span{}, false
	}
	return offset, value, true
}

func indexTabIndexEdits(fileSystem vfs.FS, entry *sitefix.File) map[int]span {
	edits := map[int]span{}
	if isAngularTemplate(fileSystem, entry.Absolute) || template.ServerTemplateMarker.Test(entry.Text) {
		return edits
	}
	roots := template.TemplateDocument(entry.Name, entry.Text, template.DialectHTML, nil).Roots
	if hasUncertainPageState(roots, entry) {
		return edits
	}
	var visit func(*template.MarkupElement)
	visit = func(element *template.MarkupElement) {
		if focusMayBeManaged(element) {
			return
		}
		if offset, edit, ok := findTabIndexEdit(element, entry); ok {
			edits[offset] = edit
		}
		for _, child := range element.Children {
			visit(child)
		}
	}
	for _, root := range roots {
		visit(root)
	}
	return edits
}

// positiveTabIndex is accessibility/site-fixes/positive-tabindex.ts.
func positiveTabIndex(fileSystem vfs.FS) sitefix.Builder {
	index := &fileIndex[map[int]span]{build: func(entry *sitefix.File) map[int]span {
		return indexTabIndexEdits(fileSystem, entry)
	}}
	return func(input sitefix.Input) *sitefix.Result {
		file, _ := input.Finding.Get("file").(string)
		line, _ := input.Finding.Int("line")
		column, _ := input.Finding.Int("column")
		if file == "" || line == 0 || column == 0 || !htmlFile.Test(file) || input.File == nil {
			return nil
		}
		offset, ok := lineOffset(input.File, line, column)
		if !ok {
			return nil
		}
		edit, ok := index.of(input.File)[offset]
		if !ok {
			return nil
		}
		return &sitefix.Result{
			Edits:          []sitefix.Edit{{Start: edit.start, End: edit.end, NewText: "0"}},
			Note:           "Review the new Tab order after moving this native control back to document order.",
			RequiresReview: true,
		}
	}
}
