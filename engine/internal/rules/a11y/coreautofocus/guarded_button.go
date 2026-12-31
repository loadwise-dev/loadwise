package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

var plainFlag = regexp.MustCompile(`^(?:props\.|this\.)?([A-Za-z_$][\w$]*)$`)

// holdsGuardedButton accepts a wrapper around a button that is disabled only while the wrapper's handler does nothing:
// whenever the click acts, activating the button from the keyboard sends the same click to the wrapper.
func holdsGuardedButton(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	body := handlerBody(context, clickHandlerName(element, document))
	if body == "" {
		return false
	}
	isNamed := isNamedButton(context)
	return rendersInside(element, context.Ancestors, document, func(button *template.MarkupElement, path []*template.MarkupElement) bool {
		disabled := template.AttributeNamed(button, "disabled")
		if disabled == nil || disabled.Value.Kind != template.MarkupValueDynamic || !isNamed(button) || button.HasSpreadAttributes ||
			hasAnyAttribute(button, ownActionNames) || slices.ContainsFunc(path[len(context.Ancestors)+1:], mayStopClick) {
			return false
		}
		flag := plainFlag.FindStringSubmatch(strings.TrimSpace(template.WrittenValue(document, disabled)))
		return flag != nil && idleWhile(body, flag[1]) && canDelegateActivation(withoutComputedDisabled(button), path)
	})
}

// ownBody is the head of the named function itself, possibly inside React's `useCallback`. A looser head would end at
// the brace of a callback, as in `save().then(() => {`, after the handler has already acted.
var ownBody = regexp.MustCompile(`^\s*(?:export\s+)?(?:(?:async\s+)?function\s+[\w$]+\s*\([^{}]*\)[^{}]*\{|` +
	`(?:(?:const|let)\s+)?[\w$]+\s*[=:]\s*(?:(?:React\.)?useCallback\(\s*)?(?:async\s*)?(?:function\s*)?(?:\([^()]*\)|[\w$]+)(?:\s*:[^={}]*)?\s*(?:=>\s*)?\{)`)

// idleWhile reports that the function does nothing while the flag is set: it first returns on the flag, or all it does
// stands in one branch that asks for the flag to be unset.
func idleWhile(body, flag string) bool {
	head := ownBody.FindString(body)
	if head == "" {
		return false
	}
	code := strings.TrimSpace(comment.ReplaceAllString(body[len(head):], ""))
	name := `(?:props\??\.|this\.)?` + regexp.QuoteMeta(flag)
	returnsFirst := template.DynamicPattern(`^if\s*\(\s*` + name + `(?:\.value)?\s*\)\s*(?:return\b\s*(?:;|\n)|\{\s*return\s*;?\s*\})`)
	onlyBranch := template.DynamicPattern(`^if\s*\(\s*!\s*` + name + `(?:\.value)?\s*(?:&&[^()|?]*)?\)\s*\{[^{}]*\}[\s;}]*$`)
	return returnsFirst.MatchString(code) || onlyBranch.MatchString(code)
}
