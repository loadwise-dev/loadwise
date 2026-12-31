package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

var eventTarget = regexp.MustCompile(`([\w$]+)\.target\b(\s*=[^=])?`)

// An editor that is only locked now and then: `contentEditable={!locked}`.
var editableUnless = regexp.MustCompile(`^\{?\s*!\s*([A-Za-z_$][\w$]*)\s*\}?$`)
var alwaysEditable = regexp.MustCompile(`^\{?\s*['"]?(?:true|plaintext-only)?['"]?\s*\}?$`)

// delegatesInEditor accepts the click handler of an editable region that looks at what inside it was clicked: Tab
// reaches the region and it is announced as a text field. With `contentEditable={editing}` the click is often what
// starts the editing, so there the region is no field yet.
func delegatesInEditor(element *template.MarkupElement, handler string, context *RuleContext) bool {
	editable := template.AttributeNamed(element, "contenteditable")
	if editable == nil {
		return false
	}
	code := handler + "\n" + handlerBody(context, clickHandlerName(element, context.Document))
	written := strings.TrimSpace(template.WrittenValue(context.Document, editable))
	if !alwaysEditable.MatchString(written) {
		lock := editableUnless.FindStringSubmatch(written)
		if lock == nil || strings.Contains(strings.ToLower(code), strings.ToLower(lock[1])) {
			return false
		}
	}
	return readsClickTarget(code)
}

// readsClickTarget: the code asks the event it receives for its target. A link has a `target` too.
func readsClickTarget(code string) bool {
	events := []string{"$event", "event"}
	for _, parameter := range receivedEvent.FindAllStringSubmatch(code, -1) {
		events = append(events, parameter[1]+parameter[2])
	}
	return slices.ContainsFunc(eventTarget.FindAllStringSubmatch(code, -1), func(read []string) bool {
		return read[2] == "" && slices.Contains(events, read[1])
	})
}
