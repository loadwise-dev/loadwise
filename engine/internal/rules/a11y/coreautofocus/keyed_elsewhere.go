package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A click needs no key handler of its own when a key reaches the same action elsewhere in the component: Escape makes
// the same call, the button that opened a layer also shuts it, or a surrounding Tab stop runs it for the chosen item.
func keyedElsewhere(element *template.MarkupElement, context *RuleContext) string {
	click := template.AttributeNamed(element, "onclick")
	handler := handlerSource(context.Document, click)
	if handler == "" {
		return ""
	}
	switch {
	case isClosingSurface(element, context) && escapeMakesSameCall(element, handler, context):
		return "Pressing Escape makes the same call as this click, so the keyboard already has the action."
	case openerShutsLayer(element, handler, context):
		return "This layer only shuts what a button opened, and pressing that button again shuts it from the keyboard."
	case tabStopRunsForItem(element, handler, context):
		return "A surrounding Tab stop moves between the items with the arrow keys and runs the same function from a key."
	case closesAfterMenuItem(element, handler, context):
		return "The element only closes the menu around its items after one of them was used, so the items are the controls."
	case clearsFromArea(element, handler, context):
		return "The click only shuts or clears something when it lands anywhere on this area, which holds the controls of the page and is none itself."
	case holdsPassedButton(element, context) && !skipsButtonClicks(element, context):
		return "A component inside the wrapper renders a native button, whose keyboard activation reaches the wrapper."
	case runsNoCode(element, context):
		return "The function this click calls has no code, so the click has no action a keyboard could miss."
	}
	return delegatedClick(element, context)
}

// isClosingSurface: only an empty layer is read this way. A close control is a button the keyboard should reach,
// whatever Escape does, also when a stylesheet draws its mark and the element is empty.
func isClosingSurface(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	return isEmptyLayer(element, document) && (isLayer(element, context) || isBlocker(element, document))
}

// The most functions that are followed from a handler to the one thing it does.
const actionDepth = 3

var ownValue = regexp.MustCompile(`\bthis\.|\.value\b`)

// comparableCode writes a call alike in a template and in a script.
func comparableCode(code string) string {
	code = strings.ReplaceAll(strings.Join(strings.Fields(code), ""), "?.", ".")
	return ownValue.ReplaceAllString(code, "")
}

var eventOnlyCall = regexp.MustCompile(`^(?:[\w$.]+\.(?:preventDefault|stopPropagation|stopImmediatePropagation|blur)\(\s*\)|console\.\w+\()`)

// soleActionReader collects what a handler does past its guards.
type soleActionReader struct {
	context *RuleContext
	source  string
	actions []string
	unread  bool
}

// soleAction is the one call or assignment the code makes, "" when it makes none or several.
func soleAction(context *RuleContext, code string, depth int) string {
	file := parseCode(code, core.ScriptKindTSX)
	if file == nil {
		return ""
	}
	reader := &soleActionReader{context: context, source: code}
	for _, statement := range tsx.Statements(file.AsNode()) {
		reader.statement(statement, depth)
	}
	if reader.unread || len(reader.actions) != 1 {
		return ""
	}
	return reader.actions[0]
}

func (reader *soleActionReader) statement(statement *ast.Node, depth int) {
	switch {
	case statement == nil || statement.Kind == ast.KindEmptyStatement:
	case ast.IsBlock(statement):
		for _, inner := range tsx.Statements(statement) {
			reader.statement(inner, depth)
		}
	case ast.IsIfStatement(statement) && statement.AsIfStatement().ElseStatement == nil:
		reader.statement(statement.AsIfStatement().ThenStatement, depth)
	case ast.IsReturnStatement(statement):
		reader.expression(statement.Expression(), depth)
	case ast.IsExpressionStatement(statement):
		reader.expression(statement.Expression(), depth)
	case ast.IsFunctionDeclaration(statement):
		reader.statement(statement.Body(), depth)
	case ast.IsVariableStatement(statement):
		reader.declaredFunction(statement, depth)
	default:
		reader.unread = true
	}
}

// declaredFunction reads `const close = () => ...`, the only declaration that is itself a handler.
func (reader *soleActionReader) declaredFunction(statement *ast.Node, depth int) {
	declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) == 1 {
		if function := memoizedFunction(bareExpression(declarations[0].Initializer())); function != nil {
			reader.body(function.Body(), depth)
			return
		}
	}
	reader.unread = true
}

func (reader *soleActionReader) body(body *ast.Node, depth int) {
	if body != nil && ast.IsBlock(body) {
		reader.statement(body, depth)
		return
	}
	reader.expression(body, depth)
}

func (reader *soleActionReader) expression(expression *ast.Node, depth int) {
	expression = bareExpression(expression)
	if expression == nil {
		return
	}
	if ast.IsFunctionExpressionOrArrowFunction(expression) {
		reader.body(expression.Body(), depth)
		return
	}
	// `ready && close()` asks first, as an `if` does.
	if isConjunction(expression) {
		reader.expression(expression.AsBinaryExpression().Right, depth)
		return
	}
	written := strings.TrimSpace(reader.source[expression.Pos():expression.End()])
	switch {
	case eventOnlyCall.MatchString(written):
	case ast.IsIdentifier(expression) || ast.IsPropertyAccessExpression(expression):
		reader.call(strings.TrimPrefix(written, "this."), written+"()", depth)
	case ast.IsCallExpression(expression) && len(tsx.Arguments(expression)) == 0:
		reader.call(strings.TrimPrefix(strings.TrimSuffix(written, "()"), "this."), written, depth)
	default:
		reader.actions = append(reader.actions, comparableCode(written))
	}
}

// call follows a function of the file that takes nothing, and keeps any other call as it is written.
func (reader *soleActionReader) call(name, written string, depth int) {
	if depth < actionDepth && identifier.MatchString(name) {
		if body := onlyBody(reader.context, name); body != "" {
			if inner := soleAction(reader.context, asStatement(body), depth+1); inner != "" {
				reader.actions = append(reader.actions, inner)
				return
			}
		}
	}
	reader.actions = append(reader.actions, comparableCode(written))
}

var methodStart = regexp.MustCompile(`^\s*(?:(?:public|protected|private|async|export)\s+)*([A-Za-z_$][\w$]*)\s*\(`)

// asStatement makes a method or a cut-off function body read as a statement of its own.
func asStatement(body string) string {
	if parseCode(body, core.ScriptKindTSX) != nil {
		return body
	}
	closed := body + "\n}"
	if methodStart.MatchString(closed) {
		closed = "function " + strings.TrimSpace(methodStart.ReplaceAllString(closed, "$1("))
	}
	return closed
}

var (
	pageHotkey = regexp.MustCompile(`\b(?:hotkeys|useHotkeys|useHotKeys|Mousetrap\.bind)\(\s*['"](?i:esc|escape)['"]\s*,\s*`)
	// The call that closes may differ only in saying whether to hand focus back.
	closingWithFlag = regexp.MustCompile(`^([\w$.]*(?i:close|dismiss|hide|cancel)[\w$]*)\((?:true|false)?\)$`)
	plainArguments  = regexp.MustCompile(`^[\w$.]+(?:\((?:(?:true|false|null|undefined|-?\d+|'[\w-]*'|"[\w-]*"|[\w$.]+\(\)|props\.[\w$.]+)(?:,(?:true|false|null|undefined|-?\d+|'[\w-]*'|"[\w-]*"))*)?\))$`)
	clearedValue    = regexp.MustCompile(`^[\w$.]+=(?:false|null|undefined|''|"")$`)
)

type escapeCodeKey struct{}

type escapeCode struct {
	code      string
	component int
}

// escapeCodes is what runs on Escape: the branch after each mention of the key, and each hotkey bound to it.
func escapeCodes(context *RuleContext) []escapeCode {
	document := context.Document
	return document.Memo(escapeCodeKey{}, func() any {
		var found []escapeCode
		text := withoutComments(document.Text)
		if listensForKeys.MatchString(text) {
			for _, key := range escapeMentions(text) {
				found = append(found, escapeCode{escapeBranch(text, key), componentAt(document, key[0])})
			}
		}
		script := withoutComments(ComponentScript(context))
		if listensForKeys.MatchString(script) {
			for _, key := range escapeMentions(script) {
				found = append(found, escapeCode{code: escapeBranch(script, key)})
			}
		}
		for _, bound := range pageHotkey.FindAllStringIndex(text, -1) {
			if servesOneElement(text, bound[0], bound[1]) {
				continue
			}
			found = append(found, escapeCode{listenerCode(context, text, bound[1], false), componentAt(document, bound[0])})
		}
		return found
	}).([]escapeCode)
}

// escapeBranch is the code after the key's name up to the next key, "" when the handler leaves on Escape.
func escapeBranch(source string, key []int) string {
	if value, isAttribute := keyAttributeCode(source, key); isAttribute {
		return value
	}
	if !asksForKey(source, key) {
		return ""
	}
	after, _, _ := strings.Cut(source[key[0]:min(key[0]+escapeReach, len(source))], "break")
	after = untilHandlerEnds(after)[key[1]-key[0]:]
	if strings.HasSuffix(strings.TrimRight(source[:key[0]], " "), "!==") {
		// Past the early return every statement belongs to Escape.
		_, after, _ = strings.Cut(after, "return")
	}
	after = untilBranchLeaves(after)
	for _, end := range []*regexp.Regexp{anotherKey, anotherKeyNumber, branchForOtherKeys} {
		if found := end.FindStringIndex(after); found != nil {
			after = after[:found[0]]
		}
	}
	if requiredModifier.MatchString(after) {
		return ""
	}
	return after
}

var negatedCall = regexp.MustCompile(`![\w$.]+\([^()]*$`)

// asksForKey rejects a test that is true for other keys: `key !== 'Escape'` counts only when it leaves the handler, and
// what follows is then the code for Escape.
func asksForKey(source string, key []int) bool {
	before := strings.TrimRight(source[max(key[0]-escapeReach, 0):key[0]], " ")
	after := source[key[1]:]
	switch {
	case source[key[0]] == '.' && strings.HasPrefix(after, "("):
		// `CSS.escape(name)` is about text.
		return false
	case strings.HasSuffix(before, "!==") || strings.HasSuffix(before, "!="):
		return leavesOnKey.MatchString(after)
	case strings.HasSuffix(before, "===") || strings.HasSuffix(before, "=="):
		return !leavesOnKey.MatchString(after)
	}
	return !negatedCall.MatchString(before) && !negatedList.MatchString(before)
}

// escapeMakesSameCall: the click does one thing, and Escape does it too, directly or through one function.
func escapeMakesSameCall(element *template.MarkupElement, handler string, context *RuleContext) bool {
	codes := escapeCodes(context)
	if len(codes) == 0 || usesLoopEntry(element, handler, context.Document) {
		return false
	}
	action := soleAction(context, handler, 0)
	if action == "" || !plainArguments.MatchString(action) && !clearedValue.MatchString(action) {
		return false
	}
	component := componentAt(context.Document, offsetOf(element, context.Document))
	return slices.ContainsFunc(codes, func(escape escapeCode) bool {
		return escape.component == component && runsAction(context, escape.code, action)
	})
}

func offsetOf(element *template.MarkupElement, document *template.MarkupDocument) int {
	return len(document.Text) - len(template.TextFrom(document, element.Line, element.Column))
}

var calledWithoutArguments = regexp.MustCompile(`\b([A-Za-z_$][\w$]*)(?:\?\.)?\(\s*\)|^\s*(?:useEscape\w*\(\s*)?([A-Za-z_$][\w$]*)\s*\)?$`)

func runsAction(context *RuleContext, code, action string) bool {
	written := comparableCode(code)
	closer := closingWithFlag.FindStringSubmatch(action)
	wanted := regexp.QuoteMeta(action)
	if closer != nil && flagIsAboutFocus(context, closer[1]) {
		wanted = regexp.QuoteMeta(closer[1]) + `\((?:true|false)?\)`
	}
	if template.DynamicPattern(`(?:^|[^\w$.])` + wanted).MatchString(written) {
		return true
	}
	if soleAction(context, strings.TrimSpace(code), 0) == action {
		return true
	}
	return slices.ContainsFunc(calledWithoutArguments.FindAllStringSubmatch(code, -1), func(called []string) bool {
		body := onlyBody(context, called[1]+called[2])
		return body != "" && soleAction(context, asStatement(body), 1) == action
	})
}

// openerShutsLayer: the layer is empty, drawn only while a state is set, its click only clears that state, and a
// button that stays in the page flips the same state.
func openerShutsLayer(element *template.MarkupElement, handler string, context *RuleContext) bool {
	document := context.Document
	if !isEmptyLayer(element, document) || !isLayer(element, context) {
		return false
	}
	state, setter := shutState(soleAction(context, handler, 0))
	if state == "" || !drawnWhile(element, state, context) {
		return false
	}
	name := regexp.QuoteMeta(state)
	flips := template.DynamicPattern(`^` + name + `=(?:!` + name + `$|` + name + `===?[\w$.]+\?(?:null|false):)|` +
		`^` + regexp.QuoteMeta(setter) + `\((?:!` + name + `\)|\(?([\w$]+)\)?=>!|` + name + `===?[\w$.]+\?(?:null|false):)`)
	component := componentAt(document, offsetOf(element, document))
	return slices.ContainsFunc(flippingButtons(context), func(button flippingButton) bool {
		return button.component == component && flips.MatchString(button.action) && staysWhile(button, state, document) && !onlyOpens(button, state, document)
	})
}

func startTag(element *template.MarkupElement, document *template.MarkupDocument) string {
	source := template.TextFrom(document, element.Line, element.Column)
	return source[:contentStart(source)]
}

// The room a `{state && (` condition takes before the element it draws.
const conditionLead = 80

// drawnWhile reports a condition on the state right around the element.
func drawnWhile(element *template.MarkupElement, state string, context *RuleContext) bool {
	document := context.Document
	name := regexp.QuoteMeta(state)
	before := offsetOf(element, document)
	lead := document.Text[max(before-conditionLead, 0):before]
	if template.DynamicPattern(`(?:\{\s*(?:!!)?` + name + `\b[^{}<>]*&&\s*\(?(?:\s*<>)?|\{#if\s+` + name + `\b[^{}]*\})\s*$`).MatchString(lead) {
		return true
	}
	directive := template.DynamicPattern(`(?:v-if|v-show|\*ngIf)="\s*(?:!!)?` + name + `\b`)
	return directive.MatchString(startTag(element, document))
}

type flippingButton struct {
	action string
	// path holds the button and everything around it.
	path      []*template.MarkupElement
	component int
}

type flippingButtonsKey struct{}

// flippingButtons are the reachable buttons of the file with what their click does, read once however many layers ask.
func flippingButtons(context *RuleContext) []flippingButton {
	document := context.Document
	return document.Memo(flippingButtonsKey{}, func() any {
		var found []flippingButton
		var collect func(elements, path []*template.MarkupElement)
		collect = func(elements, path []*template.MarkupElement) {
			for _, element := range elements {
				within := append(path[:len(path):len(path)], element)
				if element.TagName == "button" && isReachableCloser(element, path, document) {
					action := soleAction(context, handlerSource(document, template.AttributeNamed(element, "onclick")), actionDepth)
					found = append(found, flippingButton{action, within, componentAt(document, offsetOf(element, document))})
				}
				collect(element.Children, within)
			}
		}
		collect(document.Roots, nil)
		return found
	}).([]flippingButton)
}

var callForOneItem = regexp.MustCompile(`^(?:\(\s*[\w$]*\s*\)\s*=>\s*)?\{?\s*(?:this\.)?([A-Za-z_$][\w$]*)\(\s*[\w$]+(?:\.[\w$]+)*\s*\)\s*;?\s*\}?$`)
var actingKey = regexp.MustCompile(`['"](?:Enter| |Space|Spacebar|Delete|Backspace)['"]`)

// tabStopRunsForItem: the click calls a function for one item, and a Tab stop around the items moves among them with the
// arrow keys and calls that function from a key.
func tabStopRunsForItem(element *template.MarkupElement, handler string, context *RuleContext) bool {
	called := callForOneItem.FindStringSubmatch(strings.TrimSpace(handler))
	if called == nil {
		return false
	}
	return slices.ContainsFunc(context.Ancestors, func(ancestor *template.MarkupElement) bool {
		focus := template.AttributeNamed(ancestor, "tabindex")
		if focus == nil || strings.HasPrefix(strings.TrimSpace(template.WrittenValue(context.Document, focus)), "-") {
			return false
		}
		return slices.ContainsFunc(ancestor.Attributes, func(attribute *template.MarkupAttribute) bool {
			return template.KeyboardHandlerNames.Has(attribute.Name) && runsForItem(context, handlerSource(context.Document, attribute), called[1])
		})
	})
}

func runsForItem(context *RuleContext, keyHandler, function string) bool {
	named := namedHandler.FindStringSubmatch(strings.TrimSpace(keyHandler))
	if named == nil {
		return false
	}
	body := comment.ReplaceAllString(onlyBody(context, named[1]), "")
	if !strings.Contains(body, "ArrowLeft") && !strings.Contains(body, "ArrowDown") {
		return false
	}
	call := template.DynamicPattern(`(?:^|[^\w$])` + regexp.QuoteMeta(function) + `\(`)
	return slices.ContainsFunc(actingKey.FindAllStringIndex(body, -1), func(key []int) bool {
		if !asksForKey(body, key) {
			return false
		}
		end := len(body)
		if next := anotherKey.FindStringIndex(body[key[1]:]); next != nil {
			end = key[1] + next[0]
		}
		branch := body[key[1]:end]
		return call.MatchString(branch) && !requiredModifier.MatchString(branch) && usesMovedItem(branch, body[:key[0]]+body[end:])
	})
}
