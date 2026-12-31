package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A translation, a label or a heading draws text from its attributes.
var textComponent = regexp.MustCompile(`(?i)^trans$|translat|text|label|message|intl|i18n|^t$|title|typography`)

// `{icon}`, `{loading && }` and `{open ? : }`, with the tags inside taken out, draw nothing that names a control.
var drawsNoText = regexp.MustCompile(`^\{\s*(?:[\w$.]*[iI]con[\w$.]*(?:\([^()]*\))?|/\*.*\*/|[^?]*&&\s*\(?\s*\)?|[^?]*\?\s*\(?\s*\)?\s*:\s*\(?\s*\)?|)\s*\}$`)
var drawnLetter = regexp.MustCompile(`[\p{L}\p{N}]`)

// holdsText reports text or a value between the tags, which names the control, unlike an icon.
func holdsText(part *template.MarkupElement, document *template.MarkupDocument) bool {
	if slices.ContainsFunc(template.WalkElements(part.Children), func(child *template.MarkupElement) bool {
		return template.MaySupplyName(child, "alt") || template.MaySupplyName(child, "aria-label") || template.MaySupplyName(child, "v-text") || template.MaySupplyName(child, "v-t") ||
			!child.IsIntrinsic && textComponent.MatchString(child.TagName)
	}) {
		return true
	}
	return namesByText(writtenContent(part, document))
}

// namesByText reports whether the markup of an element's content writes text or a value between its tags.
func namesByText(content string) bool {
	text := withoutTags(content)
	for {
		opened := strings.IndexByte(text, '{')
		if opened < 0 {
			return drawnLetter.MatchString(text)
		}
		inside, after, closed := bracketed(text[opened:], '{', '}')
		if !closed || !drawsNoText.MatchString("{"+inside+"}") {
			return true
		}
		text = text[:opened] + " " + after
	}
}

// WritesTextBeside reports text or a value in the control that stands outside the given part of it.
func WritesTextBeside(control, part *template.MarkupElement, document *template.MarkupDocument) bool {
	return namesByText(strings.Replace(writtenContent(control, document), writtenContent(part, document), "", 1))
}

// withoutTags takes every tag out of the markup and keeps what stands between them.
func withoutTags(markup string) string {
	var kept strings.Builder
	for {
		opened := strings.IndexByte(markup, '<')
		if opened < 0 {
			kept.WriteString(markup)
			return kept.String()
		}
		kept.WriteString(markup[:opened])
		markup = markup[opened:]
		end := contentStart(markup)
		if end == 0 {
			return kept.String()
		}
		markup = markup[end:]
	}
}
