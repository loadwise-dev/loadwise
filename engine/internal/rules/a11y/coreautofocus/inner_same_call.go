package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// conditionalCalls is what a click handler calls and the conditions it asks for first, each written without spaces.
type conditionalCalls struct {
	calls      string
	conditions []string
}

// `ready ? () => open() : undefined` attaches the handler only while ready.
var attachedOnlyWhile = regexp.MustCompile(`(?s)^(!?[^?]+?)\s*\?\s*((?:async\s*)?(?:\([^()]*\)|[\w$]+)\s*=>.*?)\s*:\s*(?:undefined|null)$`)
var returnsUnasked = regexp.MustCompile(`(?s)^if\s*\((.*)\)\s*(?:return;?|\{\s*return;?\s*\})$`)

// Dropping the focus a click gave is not part of the action.
var dropsOwnFocus = regexp.MustCompile(`^[\w$]+\.currentTarget\.blur\(\)$`)

// Stands in for the event while the statement is searched for other uses of it.
const eventMarker = "\x00"

// sameCallsOf reads a handler so that two of them compare by their calls. Unlike handlerCalls it keeps a call that hands
// on the whole event, which the other control does with its own, and it sets the conditions apart.
func sameCallsOf(handler string) conditionalCalls {
	read := conditionalCalls{}
	handler = strings.ReplaceAll(strings.TrimSpace(handler), "?.", ".")
	if attached := attachedOnlyWhile.FindStringSubmatch(handler); attached != nil {
		read.conditions = append(read.conditions, compact(attached[1]))
		handler = attached[2]
	}
	if reference.MatchString(handler) {
		read.calls = handler + "()"
		return read
	}
	event, body, parsed := eventAndBody(handler)
	if !parsed {
		return conditionalCalls{}
	}
	var calls []string
	statements := topLevelStatements(comment.ReplaceAllString(body, ""))
	for index := 0; index < len(statements); index++ {
		statement := statements[index]
		if asked := returnsUnasked.FindStringSubmatch(statement); asked != nil && !innerControlGuard.MatchString(statement) {
			// What ran before the question does not depend on its answer.
			if len(calls) > 0 {
				return conditionalCalls{}
			}
			read.conditions = append(read.conditions, oppositeCondition(compact(asked[1])))
			continue
		}
		if condition, inner, ok := wholeBranch(statement); ok && len(statements) == 1 {
			read.conditions = append(read.conditions, compact(condition))
			statements, index = topLevelStatements(inner), -1
			continue
		}
		if eventOnlyStatement.MatchString(statement) || innerControlGuard.MatchString(statement) || dropsOwnFocus.MatchString(statement) {
			continue
		}
		call, ok := comparableCall(statement, event)
		if !ok {
			return conditionalCalls{}
		}
		calls = append(calls, call)
	}
	read.calls = strings.Join(calls, ";")
	return read
}

// eventAndBody splits an arrow function into its event parameter and its statements. Anything else is a template
// expression, whose event is `$event`.
func eventAndBody(handler string) (event, body string, parsed bool) {
	head := arrowHead.FindStringSubmatch(handler)
	if head == nil {
		return "$event", handler, true
	}
	event, _, _ = strings.Cut(strings.TrimSpace(head[1]+head[2]), ":")
	event = strings.TrimSpace(event)
	if event != "" && !identifier.MatchString(event) {
		return "", "", false
	}
	body = strings.TrimSpace(handler[len(head[0]):])
	if inner, block := strings.CutPrefix(body, "{"); block {
		body = strings.TrimSuffix(inner, "}")
	}
	return event, body, true
}

// wholeBranch splits `if (ready) open()` and `if (ready) { open() }`, without an `else`.
func wholeBranch(statement string) (condition, inner string, ok bool) {
	rest, found := strings.CutPrefix(statement, "if")
	rest = strings.TrimSpace(rest)
	if !found || !strings.HasPrefix(rest, "(") {
		return "", "", false
	}
	depth := 0
	for index := 0; index < len(rest); index++ {
		switch rest[index] {
		case '(':
			depth++
		case ')':
			depth--
		}
		if depth > 0 {
			continue
		}
		inner = strings.TrimSpace(rest[index+1:])
		if block, braced := strings.CutPrefix(inner, "{"); braced {
			inner, ok = strings.CutSuffix(block, "}")
			return rest[1:index], inner, ok && !strings.Contains(inner, "else")
		}
		return rest[1:index], inner, callStatement.MatchString(strings.TrimSuffix(inner, ";"))
	}
	return "", "", false
}

// comparableCall is one call or assignment, refused when it reads anything from the event: that depends on the element
// that was activated.
func comparableCall(statement, event string) (string, bool) {
	statement = strings.TrimSuffix(statement, ";")
	statement = strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(statement, "return "), "void "), "await ")
	if !callStatement.MatchString(statement) && !assignStatement.MatchString(statement) {
		return "", false
	}
	if event != "" && mentionsName(statement, event) {
		whole := regexp.MustCompile(`([(,]\s*)` + regexp.QuoteMeta(event) + `(\s*[,)])`)
		statement = whole.ReplaceAllString(statement, "${1}"+eventMarker+"${2}")
		if mentionsName(statement, event) {
			return "", false
		}
	}
	return strings.Join(strings.Fields(statement), " "), true
}

func compact(expression string) string {
	return strings.Join(strings.Fields(expression), "")
}

var singleTerm = regexp.MustCompile(`^[\w$.]+(?:\(\))?$`)

// negated writes the opposite of a condition the way it is usually written.
func oppositeCondition(condition string) string {
	if term, found := strings.CutPrefix(condition, "!"); found && singleTerm.MatchString(term) {
		return term
	}
	if singleTerm.MatchString(condition) {
		return "!" + condition
	}
	return "!(" + condition + ")"
}

// A button for small screens only is missing where most keyboards are.
var hiddenAtSomeWidth = regexp.MustCompile(`(?:^|\s)(?:(?:min|max)-)?(?:xs|sm|md|lg|xl|2xl|\[[^\]\s]*\]):(?:hidden|invisible)(?:\s|$)`)

// escapeRepeatsDismissal accepts the backdrop of a dialog, which holds a part that keeps its own clicks, when an Escape
// branch in the same component makes the same call. Toggles are left out: Escape cannot stand for opening something.
func escapeRepeatsDismissal(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	if !slices.ContainsFunc(element.Children, func(child *template.MarkupElement) bool { return keepsItsClicks(child, document) }) {
		return false
	}
	dismissal := sameCallsOf(handlerSource(document, template.AttributeNamed(element, "onclick")))
	if dismissal.calls == "" || strings.Contains(dismissal.calls, ";") || !strings.Contains(dismissal.calls, "(") ||
		togglingCall.MatchString(dismissal.calls) {
		return false
	}
	start, end := componentAround(element, document)
	body := comment.ReplaceAllString(document.Text[start:end], "")
	if matchesEscapeCall(document, body, dismissal.calls, start) {
		return true
	}
	if resolved := resolvedDismissalCall(element, dismissal.calls, context); resolved != "" {
		return matchesEscapeCall(document, body, resolved, start)
	}
	return false
}

func matchesEscapeCall(document *template.MarkupDocument, source, call string, start int) bool {
	return document.Memo(escapeCallKey{call, start}, func() any {
		return callsOnEscape(source, call)
	}).(bool)
}

var bareNamedCall = regexp.MustCompile(`^([A-Za-z_$][\w$]*)\(\)$`)

// resolvedDismissalCall reads the single non-toggling call inside a named handler declared in the same component.
func resolvedDismissalCall(element *template.MarkupElement, call string, context *RuleContext) string {
	named := bareNamedCall.FindStringSubmatch(call)
	if named == nil {
		return ""
	}
	body := ownHandlerBody(element, named[1], context)
	if body == "" {
		return ""
	}
	_, inner, found := strings.Cut(comment.ReplaceAllString(body, ""), "{")
	if !found {
		return ""
	}
	inner, _, _ = strings.Cut(inner, "\n}")
	resolved := sameCallsOf("() => { " + strings.TrimSpace(inner) + " }")
	if resolved.calls == "" || resolved.calls == call || strings.Contains(resolved.calls, ";") ||
		!strings.Contains(resolved.calls, "(") || togglingCall.MatchString(resolved.calls) {
		return ""
	}
	return resolved.calls
}

type escapeCallKey struct {
	call  string
	start int
}

func callsOnEscape(source, call string) bool {
	onEscape := regexp.MustCompile(`(?i:['"]esc(?:ape)?['"])(?:\s*:|(?:\s*&&\s*!\s*[\w$.]+\.defaultPrevented\b|[^;{}!]){0,60}?(?:\)\s*\{?|&&))\s*(?:[\w$]+\.preventDefault\(\)\s*;?\s*)?(?:this\.)?` +
		regexp.QuoteMeta(strings.TrimPrefix(call, "this.")))
	return slices.ContainsFunc(onEscape.FindAllStringIndex(source, -1), func(match []int) bool {
		// `key !== 'Escape'` and `!isHotkey('esc', event)` ask for every other key.
		question := source[strings.LastIndexAny(source[:match[0]], ";{}\n")+1 : match[0]]
		return !strings.Contains(question, "!")
	})
}

type topLevelStartsKey struct{}

// componentAround is the part of a script between the declarations at its left margin that holds the element: another
// component of the file may close something else under the same name. A template file is one component.
func componentAround(element *template.MarkupElement, document *template.MarkupDocument) (start, end int) {
	end = len(document.Text)
	if !isScriptFile(document.File) {
		return 0, end
	}
	position := end - len(template.TextFrom(document, element.Line, element.Column))
	starts := document.Memo(topLevelStartsKey{}, func() any {
		return topLevelDeclaration.FindAllStringIndex(document.Text, -1)
	}).([][]int)
	for _, declared := range starts {
		if declared[0] > position {
			return start, declared[0]
		}
		start = declared[0]
	}
	return start, end
}

// keepsItsClicks: the part's own handler only stops the click from reaching the parts around it.
func keepsItsClicks(element *template.MarkupElement, document *template.MarkupDocument) bool {
	click := template.AttributeNamed(element, "onclick")
	if click == nil {
		return false
	}
	handler := handlerSource(document, click)
	_, body, parsed := eventAndBody(strings.TrimSpace(handler))
	statements := topLevelStatements(body)
	return parsed && strings.Contains(body, "stopPropagation") &&
		!slices.ContainsFunc(statements, func(statement string) bool {
			return !eventOnlyStatement.MatchString(strings.TrimSuffix(statement, ";"))
		})
}

var onClickedAnchor = regexp.MustCompile(`^[^!|]*(?:\binstanceof\s+HTMLAnchorElement\b|\.closest\(\s*['"]a(?:\[href\])?['"]\s*\))[^!|]*$`)

// `closest('a') === null` and `instanceof HTMLAnchorElement === false` ask for a click beside the links.
var asksAgainst = regexp.MustCompile(`==\s*(?:null|undefined|false)\b`)

// actsOnlyOnAnchors: everything the named handler of a block of injected HTML does is inside the question whether a link
// was clicked. The handler may be a method or class field.
func actsOnlyOnAnchors(element *template.MarkupElement, context *RuleContext) bool {
	name := clickHandlerName(element, context.Document)
	if name == "" || !hasAnyAttribute(element, rawHtmlAttributes) {
		return false
	}
	_, body, found := strings.Cut(comment.ReplaceAllString(handlerBody(context, name), ""), "{")
	statements := topLevelStatements(body)
	if !found || len(statements) != 1 {
		return false
	}
	condition, _, ok := wholeBranch(statements[0])
	return ok && onClickedAnchor.MatchString(condition) && !asksAgainst.MatchString(condition)
}
