package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A shortcut on the window or document is a keyboard route to the click that no element shows: `Escape` closes what
// the element closes, or an arrow key turns the page the edge of the screen turns. Only the very same call counts, with
// the same literal argument: a bare function can receive something else from the click than from the key.

const literalArgument = `(?:true|false|null|undefined|-?\d+|'[\w-]*'|"[\w-]*")`

var shortcutClick = regexp.MustCompile(`^(?:(?:\(\s*[\w$]*\s*\)|[\w$]+)\s*=>\s*)?(?:\{\s*)?(?:this\.)?([A-Za-z_$][\w$.]*)\(\s*(` + literalArgument + `)\s*\)\s*;?\s*\}?$`)

// Where a key listener is registered: on the page itself, or through a hook that is about keys.
var shortcutRegistration = regexp.MustCompile(`(?:\b(?:window|document)\??\.addEventListener\(\s*['"]key(?:down|up)['"]\s*,|` +
	`\b(?:useEventListener|onKeyStroke)\(\s*(?:['"]key(?:down|up)['"]|['"]Esc(?:ape)?['"])\s*,|` +
	`\b(useEscape\w*|useHotkeys)\(|<svelte:window\b[^>]*?\bon:?keydown(?:\|\w+)*=\{)\s*`)

var listenerName = regexp.MustCompile(`^(?:this\.)?([A-Za-z_$][\w$]*)\s*[,)}]`)
var shortcutKey = regexp.MustCompile(`['"](?:Escape|Esc|esc|escape|Enter|Arrow(?:Left|Right|Up|Down))['"]|^\s*['"](?:left|right|up|down)['"]`)

// The hook is given an element to listen on, or returns the ref of the only element it serves.
var otherListenerTarget = regexp.MustCompile(`,\s*([\w$.]+)\s*$`)
var assignedResult = regexp.MustCompile(`[^=]=\s*$`)
var otherwise = regexp.MustCompile(`\}\s*else\b`)
var leavesOnKey = regexp.MustCompile(`^\s*\)\s*(?:\{\s*)?return\b`)

// The most of a registration or of a key branch that is read.
const (
	registrationReach = 600
	branchReach       = 300
	// How far before a hook call an assignment of its result is looked for.
	assignmentReach = 8
)

// shortcut is the code one key listener runs.
type shortcut struct {
	code string
	// keyed: the registration already names the key, as `useEscapeKey` does.
	keyed     bool
	component int
}

type shortcutsKey struct{}

func shortcutsOf(context *RuleContext) []shortcut {
	document := context.Document
	return document.Memo(shortcutsKey{}, func() any {
		var found []shortcut
		text := withoutComments(document.Text)
		for _, match := range shortcutRegistration.FindAllStringSubmatchIndex(text, -1) {
			if servesOneElement(text, match[0], match[1]) {
				continue
			}
			hook := ""
			if match[2] >= 0 {
				hook = text[match[2]:match[3]]
			}
			code := listenerCode(context, text, match[1], hook != "")
			found = append(found, shortcut{code: code, keyed: strings.HasPrefix(hook, "useEscape"), component: componentAt(document, match[0])})
		}
		return found
	}).([]shortcut)
}

// withoutComments blanks the comments, so that every offset still names the same place in the document.
func withoutComments(text string) string {
	blank := func(found string) string { return strings.Repeat(" ", len(found)) }
	return comment.ReplaceAllStringFunc(htmlComment.ReplaceAllStringFunc(text, blank), blank)
}

// servesOneElement reports a key hook that listens on an element instead of the page.
func servesOneElement(text string, start, end int) bool {
	registration := text[start:end]
	if strings.HasPrefix(registration, "useHotkeys") {
		return assignedResult.MatchString(text[max(0, start-assignmentReach):start])
	}
	if !strings.HasPrefix(registration, "useEventListener") {
		return false
	}
	target := otherListenerTarget.FindStringSubmatch(enclosedArguments(text[end:min(len(text), end+registrationReach)]))
	return target != nil && target[1] != "window" && target[1] != "document"
}

// listenerCode is what stands for the listener at the offset: the function it names, or the argument written in place.
func listenerCode(context *RuleContext, text string, offset int, isHook bool) string {
	after := text[offset:min(len(text), offset+registrationReach)]
	name := listenerName.FindStringSubmatch(after)
	if name == nil || isHook {
		return enclosedArguments(after)
	}
	// An effect declares its listener right before it registers it, and each effect may use the same name.
	declared := regexp.MustCompile(`\b(?:const|let|function)\s+`+regexp.QuoteMeta(name[1])+`\b`).FindAllStringIndex(text[:offset], -1)
	if declared != nil && offset-declared[len(declared)-1][0] <= 2*registrationReach {
		return declarationText(text[declared[len(declared)-1][0]:offset])
	}
	return onlyBody(context, name[1])
}

var functionStart = regexp.MustCompile(`=>|^function\b`)
var unfinishedLine = regexp.MustCompile(`(?:=>|[=&|?:(,{])\s*$`)

// declarationText is the declaration the text begins with, without the statements after it.
func declarationText(text string) string {
	depth := 0
	for index := range len(text) {
		switch text[index] {
		case '(', '{', '[':
			depth++
		case ')', ']':
			depth--
		case '}':
			depth--
			if depth == 0 && functionStart.MatchString(text[:index]) {
				return text[:index]
			}
		case ';':
			if depth == 0 {
				return text[:index]
			}
		case '\n':
			if depth == 0 && functionStart.MatchString(text[:index]) && !unfinishedLine.MatchString(text[:index]) {
				return text[:index]
			}
		}
	}
	return text
}

// enclosedArguments is the text up to the bracket that closes the call whose arguments the text begins with.
func enclosedArguments(text string) string {
	depth := 0
	for index := range len(text) {
		switch text[index] {
		case '(', '{', '[':
			depth++
		case ')', '}', ']':
			depth--
		}
		if depth < 0 {
			return text[:index]
		}
	}
	return text
}

// keyBranches is the code that follows each key the listener asks for, up to the next key.
func keyBranches(code string) []string {
	var branches []string
	for _, key := range shortcutKey.FindAllStringIndex(code, -1) {
		if requiredModifier.MatchString(code[strings.LastIndexAny(code[:key[0]], ";{}")+1 : key[0]]) {
			continue
		}
		after := code[key[1]:min(len(code), key[1]+branchReach)]
		if strings.HasSuffix(strings.TrimRight(code[:key[0]], " "), "===") && leavesOnKey.MatchString(after) {
			continue
		}
		if end := anotherKey.FindStringIndex(after); end != nil {
			after = after[:end[0]]
		}
		if other := otherwise.FindStringIndex(after); other != nil {
			after = after[:other[0]]
		}
		branches = append(branches, after)
	}
	return branches
}

// runsCall reports that the branch makes the call without asking for a modifier, itself or in a function it calls.
func runsCall(context *RuleContext, branch string, call *regexp.Regexp) bool {
	if found := call.FindStringIndex(branch); found != nil {
		return !requiredModifier.MatchString(branch[:found[0]])
	}
	return slices.ContainsFunc(functionCall.FindAllStringSubmatch(branch, -1), func(called []string) bool {
		return call.MatchString(functionHeader.ReplaceAllString(onlyBody(context, called[1]), ""))
	})
}

// namedByLoop: the loop around the element gives the function's name, or the object it belongs to, another meaning.
func namedByLoop(function string, element *template.MarkupElement, document *template.MarkupDocument) bool {
	owner, _, _ := strings.Cut(function, ".")
	name := regexp.QuoteMeta(owner)
	loop := template.DynamicPattern(`\.map\(\s*\(?\s*(?:\{[^{}]*)?\b` + name + `\b|v-for="[^"]*\b` + name + `\b[^"]*\s(?:in|of)\s|\{#each\b[^{}]*\sas\b[^}]*\b` + name + `\b`)
	after := template.TextFrom(document, element.Line, element.Column)
	start := len(document.Text) - len(after)
	return loop.MatchString(document.Text[max(0, start-loopReach):start] + after[:contentStart(after)])
}

// repeatsShortcut reports that a shortcut of the same component makes exactly the click's call.
func repeatsShortcut(element *template.MarkupElement, handler string, context *RuleContext) bool {
	written := shortcutClick.FindStringSubmatch(strings.TrimSpace(handler))
	if written == nil {
		return false
	}
	function, argument := written[1], written[2]
	shortcuts := shortcutsOf(context)
	if len(shortcuts) == 0 || namedByLoop(function, element, context.Document) {
		return false
	}
	call := regexp.MustCompile(`(?:^|[^\w$.]|\bthis\.)` + regexp.QuoteMeta(function) + `(?:\?\.)?\(\s*` + regexp.QuoteMeta(argument) + `\s*\)`)
	row := componentAt(context.Document, len(context.Document.Text)-len(template.TextFrom(context.Document, element.Line, element.Column)))
	return slices.ContainsFunc(shortcuts, func(listener shortcut) bool {
		branches := keyBranches(listener.code)
		if listener.keyed {
			branches = []string{listener.code}
		}
		return listener.component == row && slices.ContainsFunc(branches, func(branch string) bool { return runsCall(context, branch, call) })
	})
}
