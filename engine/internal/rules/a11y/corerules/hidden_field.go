package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const unshownFieldReason = "This field is written `hidden` and no style in this file selects it, so it is not shown and needs no label. Check that no other stylesheet shows it."

var writtenStyleBlock = regexp.MustCompile(`(?is)<style\b([^>]*)>(.*?)</style>`)
var writtenStyleComment = regexp.MustCompile(`(?s)/\*.*?\*/`)

// A selector is the text before an opening brace, after the previous rule or declaration.
var styleSelector = regexp.MustCompile(`([^{};]*)\{`)

// Styles that come from elsewhere, or are built while the page runs, cannot be read here.
var unreadableStyle = regexp.MustCompile(`@import|@use|@forward|@include|@extend|\$\{|#\{|^\s*\{\s*[^\s\x60'"]`)

// Indented styles have no braces, and a `src` loads the styles from elsewhere.
var unreadableStyleTag = regexp.MustCompile(`(?i)\bsrc\s*=|\blang\s*=\s*["']?(?:sass|styl)|/\s*$`)

// Script that shows elements again by these means can reach the field.
var revealsByScript = regexp.MustCompile(`\.hidden\s*=[^=]|(?:remove|toggle)Attribute\(\s*["']hidden|\.style\.display\b|\$\([^()]*\)\.(?:show|toggle|fadeIn|slideDown)\(`)

// Besides its tag name, a selector can reach a plain field by being universal, by one of its attributes, or by a
// pseudo-class alone, as in `.row :not(label)`. `:root` and `:host` are never a field, and `:global`, `:deep` and
// `:slotted` only wrap a selector.
var anyElementSelector = regexp.MustCompile(`\*|\[|(?:^|[\s>+~,(]):(?:not|is|where|has|nth|first|last|only|empty|hover|focus|active|disabled|enabled|required|optional|read|valid|invalid|user|placeholder|autofill|in-range|out-of|default|checked|indeterminate|dir|lang)\b`)

// hiddenFieldStaysHiddenReason: a `hidden` field stays hidden although the file has styles, because a style only shows it
// again when one of its selectors reaches it.
func hiddenFieldStaysHiddenReason(element *template.MarkupElement, context *RuleContext) string {
	if !context.HasStylesheet || element.HasSpreadAttributes || !isVisuallyHiddenInStaticHtml(element) {
		return ""
	}
	// A class or an id can be selected by names the file does not spell out, such as `&__field`.
	if slices.ContainsFunc([]string{"class", "classname", "id"}, func(name string) bool { return template.HasAttribute(element, name) }) {
		return ""
	}
	if revealsByScript.MatchString(context.Document.Text) || !stylesCannotReach(context.Document.Text, element.TagName) {
		return ""
	}
	return unshownFieldReason
}

// stylesCannotReach needs every stylesheet of the file to be written in it.
func stylesCannotReach(source, tagName string) bool {
	blocks := writtenStyleBlock.FindAllStringSubmatch(source, -1)
	if len(blocks) == 0 || len(blocks) != strings.Count(source, "<style") || strings.Contains(source, "<link") {
		return false
	}
	tag := regexp.MustCompile(`(?i)(?:^|[\s>+~,(])` + regexp.QuoteMeta(tagName) + `(?:[^\w-]|$)`)
	return !slices.ContainsFunc(blocks, func(block []string) bool {
		styles := writtenStyleComment.ReplaceAllString(block[2], "")
		if unreadableStyleTag.MatchString(block[1]) || unreadableStyle.MatchString(styles) {
			return true
		}
		return slices.ContainsFunc(styleSelector.FindAllStringSubmatch(styles, -1), func(selector []string) bool {
			return tag.MatchString(selector[1]) || anyElementSelector.MatchString(selector[1])
		})
	})
}
