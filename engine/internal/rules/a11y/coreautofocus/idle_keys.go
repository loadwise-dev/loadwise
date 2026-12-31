package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// Keys that close, move or delete something, but press no button.
const idleKeys = `(?:Esc(?:ape)?|Tab|(?:Arrow)?(?:Up|Down|Left|Right)|Delete|Backspace|Home|End|PageUp|PageDown)`

var (
	keyWithModifiers = regexp.MustCompile(`^(?:@|v-on:|\()key(?:down|up)((?:\.[\w-]+)+)`)
	idleKeyModifier  = regexp.MustCompile(`(?i)^` + idleKeys + `$`)
	// `(event) => { if (event.key === 'Escape') close(); }` and `(event) => event.key === 'Escape' && close()`.
	idleKeyHandler = regexp.MustCompile(`^\(?\s*[\w$]+(?:\s*:[^()]*)?\)?\s*=>\s*(?:\{\s*if\s*\(\s*[\w$]+\.key\s*===?\s*['"]` + idleKeys + `['"]\s*\)\s*(?:\{[^{}]*\}|[^;{}]*;?)\s*\}|[\w$]+\.key\s*===?\s*['"]` + idleKeys + `['"]\s*&&[^|{}]*)$`)
	eventModifiers = []string{"stop", "prevent", "self", "exact", "once", "capture", "passive", "ctrl", "shift", "alt", "meta", "control"}
)

// hasActivationKeys is hasKeyHandler without the handlers that only answer keys which press no button.
func hasActivationKeys(element *template.MarkupElement, document *template.MarkupDocument) bool {
	return slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		return template.KeyboardHandlerNames.Has(attribute.Name) && handlerMayActivate(attribute) && !answersOnlyIdleKeys(attribute, document)
	})
}

func answersOnlyIdleKeys(attribute *template.MarkupAttribute, document *template.MarkupDocument) bool {
	if idleKeyHandler.MatchString(strings.TrimSpace(handlerSource(document, attribute))) {
		return true
	}
	written := keyWithModifiers.FindStringSubmatch(template.TextFrom(document, attribute.Line, attribute.Column))
	if written == nil {
		return false
	}
	keys := slices.DeleteFunc(strings.Split(written[1][1:], "."), func(modifier string) bool { return slices.Contains(eventModifiers, modifier) })
	return len(keys) > 0 && !slices.ContainsFunc(keys, func(key string) bool { return !idleKeyModifier.MatchString(strings.ReplaceAll(key, "-", "")) })
}
