package coreautofocus

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// What shuts a layer: `open = false`, `menu = null`, `setOpen(false)`, or `onOpenChange(false)` for a state the owner
// keeps and hands in as `open`.
var shutsState = regexp.MustCompile(`^([\w$]+)=(?:false|null)$|^(set([A-Z][\w$]*)|(?:props\.)?on([A-Z][\w$]*)Change)\((?:false|null)\)$`)

// shutState is the state an action switches off and the function that sets it, both "" for any other action.
func shutState(action string) (state, setter string) {
	shut := shutsState.FindStringSubmatch(action)
	if shut == nil {
		return "", ""
	}
	if shut[1] != "" {
		return shut[1], "set" + strings.ToUpper(shut[1][:1]) + shut[1][1:]
	}
	state = shut[3] + shut[4]
	return strings.ToLower(state[:1]) + state[1:], shut[2]
}

// onlyOpens: the button asks for the closed state first, `!open && setOpen(!open)`, so pressing it again does nothing.
func onlyOpens(button flippingButton, state string, document *template.MarkupDocument) bool {
	handler := handlerSource(document, template.AttributeNamed(button.path[len(button.path)-1], "onclick"))
	return regexp.MustCompile(`!\s*` + regexp.QuoteMeta(state) + `\s*(?:&&|\)\s*(?:\{\s*)?set)|(?:^|[^\w$.!])` + regexp.QuoteMeta(state) + `\s*\)\s*(?:\{\s*)?return\b`).MatchString(handler)
}
