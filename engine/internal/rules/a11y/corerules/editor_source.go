package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const hiddenEditorSourceReason = "Editor.md keeps this hidden textarea as the source of the editor it builds around it, so the visitor never reaches this field."

var editorMdScript = regexp.MustCompile(`(?:^|/)editormd(?:\.min)?\.js$`)

type editorMdPageKey struct{}

// editorSourceReason says why a hidden textarea needs no label: the page builds Editor.md on the element around it.
func editorSourceReason(element *template.MarkupElement, context *RuleContext) string {
	document := context.Document
	if element.TagName != "textarea" || !template.HasHiddenInlineStyle(element, false, template.HiddenStyleSelf) || len(context.Ancestors) == 0 {
		return ""
	}
	id, written := template.StaticAttributeText(context.Ancestors[len(context.Ancestors)-1], "id")
	if !written || id == "" || !document.Memo(editorMdPageKey{}, func() any {
		return slices.ContainsFunc(template.WalkElements(document.Roots), loadsEditorMd)
	}).(bool) {
		return ""
	}
	builds := regexp.MustCompile(`\beditormd\(\s*["']` + regexp.QuoteMeta(id) + `["']`)
	scripts := document.Memo(pageScriptsKey{}, func() any { return readPageScripts(context) }).([]*pageScript)
	if builds.MatchString(document.Text) || slices.ContainsFunc(scripts, func(script *pageScript) bool { return builds.MatchString(script.source) }) {
		return hiddenEditorSourceReason
	}
	return ""
}

func loadsEditorMd(element *template.MarkupElement) bool {
	address, written := template.StaticAttributeText(element, "src")
	address, _, _ = strings.Cut(address, "?")
	return element.TagName == "script" && written && editorMdScript.MatchString(address)
}
