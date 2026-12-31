package corerules

import (
	"slices"
	"strings"
	"sync"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const localisedTextReason = "A script in this package reads this element's message-key attribute and writes the message into this element when the page runs. Check the message it supplies."

// A lookup of the attribute by name. Angular's own `i18n` marker is read by its compiler and never looked up like this.
var i18nAttributeLookup = regexp.MustCompile(`getAttribute\(\s*["'\x60]i18n["'\x60]\s*\)|["'\x60]\[i18n\]["'\x60]`)

var i18nAttributeEvidence = sourceEvidence{
	key: rule.NewKey[*sync.Map]("a11y.package-i18n-attribute"),
	matches: func(source string) bool {
		return strings.Contains(source, "i18n") && i18nAttributeLookup.MatchString(source)
	},
}

// Targets of an `i18n="target:id"` entry that give the element a name; the others fill placeholders and data.
var namingTargets = []string{"html", "+html", "aria-label"}

// namesByI18nKey is true when the value asks for a message as text or as a naming attribute.
func namesByI18nKey(element *template.MarkupElement) bool {
	value, _ := template.StaticAttributeText(element, "i18n")
	return slices.ContainsFunc(strings.Split(value, ","), func(entry string) bool {
		target, _, targeted := strings.Cut(strings.TrimSpace(entry), ":")
		return strings.TrimSpace(entry) != "" && (!targeted || slices.Contains(namingTargets, target))
	})
}

func namedByLocalisationScript(element *template.MarkupElement, context *RuleContext) bool {
	return (namesByI18nKey(element) && packageSourcesShow(context.FileSystem, context.Document.File, i18nAttributeEvidence)) ||
		namedByLocalisedAttribute(element, context) || namedByPageLoop(element, context)
}
