package coreautofocus

import regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"

// Vue and Angular name the key in the event, `@keydown.enter="pick"`, so the handler itself never does.
var (
	enterModifier       = regexp.MustCompile(`(?:(?:@|v-on:)key(?:down|up)(?:\.\w+)*?\.enter(?:\.\w+)*|\(key(?:down|up)\.enter\))\s*=\s*"\s*(?:this\.)?([A-Za-z_$][\w$]*)(?:\([^()"]*\))?\s*"`)
	arrowModifier       = regexp.MustCompile(`(?:(?:@|v-on:)key(?:down|up)(?:\.\w+)*?\.(?:down|arrow-down)\b|\(key(?:down|up)\.arrowdown\))`)
	modifierBeforeEnter = regexp.MustCompile(`\.(?:ctrl|alt|shift|meta)\b`)
)

// modifierPickCodes are the functions bound to Enter in a file that binds the arrow keys too.
func modifierPickCodes(context *RuleContext, text string) []pickCode {
	if !arrowModifier.MatchString(text) {
		return nil
	}
	var found []pickCode
	for _, bound := range enterModifier.FindAllStringSubmatchIndex(text, -1) {
		if modifierBeforeEnter.MatchString(text[bound[0]:bound[2]]) {
			continue
		}
		body := onlyBody(context, text[bound[2]:bound[3]])
		if body != "" {
			found = append(found, pickCode{code: body, component: componentAt(context.Document, bound[0])})
		}
	}
	return found
}
