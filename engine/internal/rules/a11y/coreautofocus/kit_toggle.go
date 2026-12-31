package coreautofocus

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// `onCheckedChange` is how the Radix, Base UI and shadcn switches and checkboxes report a change. They render a
// button that takes focus and answers the keyboard.

var kitToggleName = regexp.MustCompile(`^(?:Switch|Checkbox)(?:\.Root)?$`)

var storesAnswer = regexp.MustCompile(`^(?:set([A-Z][\w$]*)|\(\s*([\w$]+)(?:\s*:\s*[\w$ |]+)?\s*\)\s*=>\s*set([A-Z][\w$]*)\(\s*(?:!!|Boolean\()?\s*([\w$]+)\s*\)?\s*\))$`)

func isKitToggle(part *template.MarkupElement) bool {
	return kitToggleName.MatchString(part.TagName) && template.HasAttribute(part, "checked") &&
		template.HasAttribute(part, "oncheckedchange") && !template.HasAttribute(part, "disabled")
}

// toggledFlag is the flag the switch shows and sets to its new value, "" when it does anything else.
func toggledFlag(part *template.MarkupElement, document *template.MarkupDocument) string {
	shown := strings.Trim(template.WrittenValue(document, template.AttributeNamed(part, "checked")), "{} ")
	change := handlerSource(document, template.AttributeNamed(part, "oncheckedchange"))
	stored := storesAnswer.FindStringSubmatch(strings.TrimSpace(change))
	if stored == nil || stored[2] != stored[4] {
		return ""
	}
	setter := stored[1] + stored[3]
	flag := strings.ToLower(setter[:1]) + setter[1:]
	if flag != shown {
		return ""
	}
	return flag
}
