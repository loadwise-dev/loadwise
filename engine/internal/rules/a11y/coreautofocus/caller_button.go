package coreautofocus

import (
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A slot for a button: the caller's own button, or else the default one written here. Either way a button sits
// inside the element and its keyboard activation reaches it. `hideButton || <Button>` is a question, so `||` does not count.
var buttonSlot = regexp.MustCompile(`^\{\s*(?:(?:this\.)?props\.)?\w*(?:Button|Btn)\s*\?\?\s*\(?\s*<(?:[\w.]*\.)?(?:\w*Button|button)\b`)

// A caller's trigger written either as an element or as a function that returns one.
var renderedTrigger = regexp.MustCompile(`^\{\s*typeof\s+((?:(?:this\.)?props\.)?` + triggerNames + `)\s*===?\s*['"]function['"]\s*\?\s*` +
	`(?:(?:this\.)?props\.)?` + triggerNames + `\([\w$]*\)\s*:\s*(?:(?:this\.)?props\.)?` + triggerNames + `\s*\}$`)

var ownClickInSlot = regexp.MustCompile(`\bonClick\b|\bdisabled\b|\btabIndex\b|\basChild\b|\b(?:as|component)=|\{\.\.\.`)

func holdsButtonSlot(content string) bool {
	return buttonSlot.MatchString(content) && !ownClickInSlot.MatchString(content)
}

// rendersCallersTrigger: the trigger is a prop, not a value made here or a text.
func rendersCallersTrigger(content string, document *template.MarkupDocument) bool {
	trigger := renderedTrigger.FindStringSubmatch(content)
	return trigger != nil && !triggerIsText.MatchString(document.Text) && isReceived(trigger[1], document)
}
