package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A decoy catches a password manager or a bot. Its own attributes say so.
var decoyName = regexp.MustCompile(`(?i)honey-?_?pot|(?:^|[\s_-])(?:fake|decoy|dummy)`)
var offscreenStyle = regexp.MustCompile(`(?:left|top)['"]?\s*:\s*['"]?-\d{3,}|opacity['"]?\s*:\s*['"]?0['"]?\s*(?:[,;}]|$)`)
var invisibleClass = regexp.MustCompile(`(?:^|\s)(?:sr-only|opacity-0|visually-hidden|-(?:left|top)-\[\d{3,}\w*\])(?:\s|$)`)

// writtenOrExpression is the value of an attribute as the source writes it, `-1` for `tabIndex={-1}`.
func writtenOrExpression(element *template.MarkupElement, name string, document *template.MarkupDocument) string {
	attribute := template.AttributeNamed(element, name)
	if attribute == nil {
		return ""
	}
	if value := strings.TrimSpace(template.WrittenValue(document, attribute)); value != "" {
		return value
	}
	return attribute.Value.Text
}

// hiddenStandInReason: the field is out of the tab order and out of sight, so nobody is meant to fill it in.
func hiddenStandInReason(element *template.MarkupElement, document *template.MarkupDocument) string {
	written := func(name string) string { return writtenOrExpression(element, name, document) }
	if written("tabindex") != "-1" {
		return ""
	}
	if decoyName.MatchString(written("name")) || decoyName.MatchString(written("id")) || decoyName.MatchString(written("class")) {
		return "This field is a decoy for password managers or bots and is out of the tab order. Check that assistive technology does not reach it."
	}
	// A field people operate through another control may still announce itself, so only one nobody can fill counts.
	if template.HasAttribute(element, "readonly") && (offscreenStyle.MatchString(written("style")) || invisibleClass.MatchString(written("class"))) {
		return "This read-only field is invisible and out of the tab order, so nobody fills it in. Check that assistive technology does not reach it."
	}
	return ""
}
