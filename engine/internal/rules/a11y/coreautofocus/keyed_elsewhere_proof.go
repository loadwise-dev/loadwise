package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// What must hold before a key elsewhere counts as the click's own action: which code a key really reaches, and
// whether the control that has the key is there while the click is.

var (
	// `@keydown.esc="..."`, `(keydown.escape)="..."` and `onEscapeKeyDown={...}`: only the value runs on the key.
	keyAttributeValue  = regexp.MustCompile(`^[\w.|-]*\)?=(["'{])`)
	negatedList        = regexp.MustCompile(`!\s*\(?\[[^\[\]]*$`)
	blockOfKey         = regexp.MustCompile(`^[^{};]*\)\s*\{`)
	endsByLeaving      = regexp.MustCompile(`\breturn\b[^;{}]*;?\s*$`)
	branchForOtherKeys = regexp.MustCompile(`\belse\b|\bdefault\s*:`)
)

// keyAttributeCode is the value of the attribute that names the key, false when the key is named in code.
func keyAttributeCode(source string, key []int) (string, bool) {
	opened := keyAttributeValue.FindStringSubmatchIndex(source[key[1]:min(len(source), key[1]+escapeReach)])
	if opened == nil || strings.ContainsAny(source[key[0]:key[0]+1], `'"`) {
		return "", false
	}
	value := source[key[1]+opened[1]:]
	if quote := source[key[1]+opened[2] : key[1]+opened[3]]; quote != "{" {
		value, _, _ = strings.Cut(value, quote)
		return value, true
	}
	return enclosedArguments(value), true
}

// untilBranchLeaves drops the code after `if (key === 'Escape') { clear(); return }`, which other keys reach.
func untilBranchLeaves(code string) string {
	opening := blockOfKey.FindStringIndex(code)
	if opening == nil {
		return code
	}
	block := enclosedArguments(code[opening[1]:])
	if endsByLeaving.MatchString(block) {
		return code[:opening[1]+len(block)]
	}
	return code
}

var focusFlag = regexp.MustCompile(`^\(\s*[\w$]*[fF]ocus[\w$]*\s*\??\s*[:=,)]`)

// flagIsAboutFocus: `close(true)` and `close(false)` do the same only when the flag says where the focus goes. In an
// editor it may as well say whether to save.
func flagIsAboutFocus(context *RuleContext, function string) bool {
	body := onlyBody(context, function)
	parameters := strings.IndexByte(body, '(')
	return parameters >= 0 && focusFlag.MatchString(body[parameters:])
}

// usesLoopEntry: the click calls something the loop around it hands out, which has another meaning outside the loop.
func usesLoopEntry(element *template.MarkupElement, handler string, document *template.MarkupDocument) bool {
	return slices.ContainsFunc(nameOrProperty.FindAllString(handler, -1), func(name string) bool {
		return !strings.HasPrefix(name, ".") && namedByLoop(name, element, document)
	})
}

var blockerName = regexp.MustCompile(`(?i)(?:modal|dialog|screen|page|click|ui)[-_]?blocker`)

// isBlocker accepts a layer named after what it does to the page behind a dialog.
func isBlocker(element *template.MarkupElement, document *template.MarkupDocument) bool {
	for _, name := range []string{"class", "classname"} {
		if attribute := template.AttributeNamed(element, name); attribute != nil {
			written := template.WrittenValue(document, attribute)
			return blockerName.MatchString(written) && !smallControlName.MatchString(written)
		}
	}
	return false
}

const attributeText = `=(?:"[^"]*"|'[^']*'|\{(?:[^{}]|\{[^{}]*\})*\})`

var (
	presenceAttribute = regexp.MustCompile(`(?:v-if|v-else-if|v-show|\*ngIf|\b(?:hidden|disabled|inert|(?i:tabindex))\]?)` + attributeText)
	styleAttribute    = regexp.MustCompile(`(?:\bclass(?:Name)?|\bngClass|\bstyle)[\w.-]*\]?` + attributeText)
	hidingStyle       = regexp.MustCompile(`(?i)hid|invisible|display|visibility|opacity|collapse`)
	elseBranch        = regexp.MustCompile(`\sv-else[\s>]`)
)

// staysWhile reports that nothing on the button or around it asks for the state, so it can still be pressed when the
// state is set.
func staysWhile(button flippingButton, state string, document *template.MarkupDocument) bool {
	name := regexp.MustCompile(`(?:^|[^\w$])` + regexp.QuoteMeta(state) + `(?:$|[^\w$])`)
	if isScriptFile(document.File) && drawnByCondition(button.path[len(button.path)-1], name, document) {
		return false
	}
	return !slices.ContainsFunc(button.path, func(step *template.MarkupElement) bool {
		tag := startTag(step, document)
		// Block syntax such as `{#if}` stands outside the tag, where a condition on the state would not be seen.
		unseen := step.IsConditional && !isScriptFile(document.File) && !strings.HasSuffix(document.File, ".vue")
		return unseen || elseBranch.MatchString(tag) ||
			slices.ContainsFunc(presenceAttribute.FindAllString(tag, -1), name.MatchString) ||
			slices.ContainsFunc(styleAttribute.FindAllString(tag, -1), func(style string) bool {
				return name.MatchString(style) && hidingStyle.MatchString(style)
			})
	})
}

var codeBlockLead = regexp.MustCompile(`(?:\)|=>|\belse|\btry)\s*$`)

// The room the arrow or bracket before a code block takes.
const blockLeadReach = 20

// drawnByCondition reads the JSX expressions around the element, `{!open && (` or `{open ? <Panel /> : `, from the
// inside out up to the function that returns them.
func drawnByCondition(element *template.MarkupElement, state *regexp.Regexp, document *template.MarkupDocument) bool {
	text := document.Text
	var own []byte
	depth := 0
	for index := offsetOf(element, document) - 1; index >= 0; index-- {
		switch character := text[index]; {
		case character == '}':
			depth++
		case character == '{' && depth > 0:
			depth--
		case character == '{':
			if codeBlockLead.MatchString(text[max(0, index-blockLeadReach):index]) {
				return false
			}
			slices.Reverse(own)
			if state.Match(own) {
				return true
			}
			own = own[:0]
		case depth == 0:
			own = append(own, character)
		}
	}
	return false
}

var movedState = regexp.MustCompile(`(?:^|[^\w$.])(?:this\.(?:state\.)?)?([A-Za-z_$][\w$]*)(?:\.(?:value|current))?\s*(?:\+\+|--|[+-]?=[^=>])|\bset([A-Z][\w$]*)\(`)
var localNames = regexp.MustCompile(`\b(?:const|let|var)\s+[\w$]+\s*=`)
var stateUpdate = regexp.MustCompile(`\bsetState\(\s*\{\s*([\w$]+)\s*:`)

// movedNames are the states the code changes, which for the arrow keys is the place of the chosen item.
func movedNames(code string) []string {
	var names []string
	for _, moved := range movedState.FindAllStringSubmatch(localNames.ReplaceAllString(code, " "), -1) {
		if name := moved[1]; name != "" {
			names = append(names, name)
		} else if moved[2] != "State" {
			names = append(names, strings.ToLower(moved[2][:1])+moved[2][1:])
		}
	}
	for _, updated := range stateUpdate.FindAllStringSubmatch(code, -1) {
		names = append(names, updated[1])
	}
	return names
}

// usesMovedItem: the key's branch reads what the rest of the handler moves. Without that it acts on a fixed item, such
// as Backspace on the last one.
func usesMovedItem(branch, others string) bool {
	return slices.ContainsFunc(movedNames(others), func(name string) bool {
		return regexp.MustCompile(`(?:^|[^\w$])` + regexp.QuoteMeta(name) + `(?:$|[^\w$])`).MatchString(branch)
	})
}

// Without a semicolon the line ends the return.
var leavesOnActivationLine = regexp.MustCompile(`[^!=]===?\s*(?:['"\x60](?:Enter|\s|Space|Spacebar)['"\x60]|13|32)\s*\)\s*\{?\s*return[ \t]*\r?\n`)

var spaceBetweenWords = regexp.MustCompile(`\.(?:join|split)\(\s*['"\x60] ['"\x60]\s*\)`)

// answersActivation is the method's code when it acts on Enter or Space, "" when it leaves on them or only keeps them
// from the browser.
func answersActivation(body string) string {
	if leavesOnActivation.MatchString(body) || leavesOnActivationLine.MatchString(body) || onlyKeepsKeyBack.MatchString(body) {
		return ""
	}
	return spaceBetweenWords.ReplaceAllString(body, "")
}
