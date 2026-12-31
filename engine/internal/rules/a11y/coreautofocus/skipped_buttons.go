package coreautofocus

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// The ways a handler asks whether the click landed on a button. The first group is the comparison, if there is one.
var buttonTest = regexp.MustCompile(`(?:tagName|nodeName)(?:\??\.to(?:Lower|Upper)Case\(\))?\s*(===?|!==?)\s*['"](?i:button)['"]|` +
	`\.(?:closest|matches)(?:\?\.)?(?:<[^<>]*>)?\(\s*['"\x60](?:[^'"\x60]*[\s,])?button\b[^'"\x60]*['"\x60]\s*\)|` +
	`\binstanceof\s+HTMLButtonElement\b|` +
	`\[[^\[\]]*['"](?i:button)['"][^\[\]]*\]\.includes\([^;{}&|]*?(?:tagName|nodeName)(?:\??\.to(?:Lower|Upper)Case\(\))?\s*\)|` +
	`\bis(?:Interactive|Button)\w*\(\s*[\w$.]*\s*\)`)

// What may stand between a "not" and the test it turns around, such as `!(event.target as HTMLElement)?`.
const testedTarget = `[\w$.?()<>\s]*$`

var negations = regexp.MustCompile(`(!+)` + testedTarget)
var keptAnswer = regexp.MustCompile(`\b(?:const|let|var)\s+([\w$]+)\s*(?::[^=;]*)?=[\s!]*` + testedTarget)

var leavesAfterTest = regexp.MustCompile(`^[^;{}]*\)\s*(?:\{[^{}]*?)?\breturn\b`)
var guardedByCondition = regexp.MustCompile(`^[^;{}]*\)`)

// skipsButtonClicks reports a handler that leaves a click on a button alone. Activating a button inside then does not
// run the wrapper's action, so that button offers nothing in its place.
func skipsButtonClicks(element *template.MarkupElement, context *RuleContext) bool {
	handler := handlerSource(context.Document, template.AttributeNamed(element, "onclick"))
	body := withoutComments(handler + "\n" + namedBody(context, handler))
	for _, test := range buttonTest.FindAllStringSubmatchIndex(body, -1) {
		before, after := statementBefore(body[:test[0]]), body[test[1]:]
		negated := isNegated(before) != (test[2] >= 0 && body[test[2]] == '!')
		if kept := keptAnswer.FindStringSubmatch(before); kept != nil {
			if answerSkips(after, kept[1], negated) {
				return true
			}
		} else if skipsWhen(negated, after) {
			return true
		}
	}
	return false
}

func statementBefore(code string) string {
	return code[strings.LastIndexAny(code, ";{}")+1:]
}

func isNegated(before string) bool {
	found := negations.FindStringSubmatch(before)
	return found != nil && len(found[1])%2 == 1
}

// answerSkips follows `const onButton = event.target.closest('button')` to the conditions that ask for it.
func answerSkips(code, name string, negated bool) bool {
	for _, use := range regexp.MustCompile(`(?:^|[^\w$.])(`+regexp.QuoteMeta(name)+`)(?:[^\w$]|$)`).FindAllStringSubmatchIndex(code, -1) {
		if skipsWhen(negated != isNegated(statementBefore(code[:use[2]])), code[use[3]:]) {
			return true
		}
	}
	return false
}

// skipsWhen: `if (button) return` and `if (!button) act()` both keep the action from a button.
func skipsWhen(negated bool, after string) bool {
	leaves := leavesAfterTest.MatchString(after)
	return negated != leaves && (leaves || guardedByCondition.MatchString(after))
}
