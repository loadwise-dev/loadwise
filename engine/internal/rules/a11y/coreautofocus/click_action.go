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

// clickAction is what a handler does, read from its syntax tree, so that a wrapper and a control inside or beside it
// compare by their calls and by what each of them asks for first.
type clickAction struct {
	// calls are the calls and assignments in order, without spaces.
	calls string
	// asks are the terms that must hold before anything runs.
	asks []string
	// flips: running it twice takes it back.
	flips bool
	// stops: the handler keeps the click from the elements around.
	stops bool
	// followed: read from the function the handler runs, not from the handler itself.
	followed bool
	// skipsButtons: a click that landed on a button or link is left alone.
	skipsButtons bool
}

type clickActionReader struct {
	source string
	event  string
	// reported is what the control hands to its handler: the opposite of the state it shows.
	reported string
	action   clickAction
	calls    []string
	// targets are the names the handler gives the clicked element.
	targets []string
	unread  bool
}

// readClickAction reads a handler as written, nil when it does anything that cannot be compared. The state is what a
// checkbox shows, "" for a click.
func readClickAction(handler, state string) *clickAction {
	handler = strings.TrimSpace(handler)
	source := "(" + handler + ")"
	file := parseCode(source, core.ScriptKindTSX)
	if file == nil {
		// A template also writes statements: `open = false; save()`.
		source = handler
		if file = parseCode(source, core.ScriptKindTSX); file == nil {
			return nil
		}
	}
	reader := &clickActionReader{source: source, event: "$event"}
	if state != "" {
		reader.reported = oppositeTerm(renderTerm(state))
	}
	statements := tsx.Statements(file.AsNode())
	if len(statements) == 1 && ast.IsExpressionStatement(statements[0]) {
		reader.handler(statements[0].Expression())
	} else {
		reader.statements(statements)
	}
	return reader.result()
}

// readFunctionAction reads a declared function that a handler runs without arguments of its own.
func readFunctionAction(source string, function *ast.Node) *clickAction {
	reader := &clickActionReader{source: source}
	reader.function(function)
	return reader.result()
}

func (reader *clickActionReader) result() *clickAction {
	if reader.unread || len(reader.calls) == 0 {
		return nil
	}
	reader.action.calls = strings.Join(reader.calls, ";")
	written := strings.Join(append(reader.action.asks, reader.action.calls), ";")
	if slices.ContainsFunc(reader.targets, func(name string) bool { return usesName(written, name) }) {
		return nil
	}
	return &reader.action
}

// handler reads the value of the attribute: a function, the name of one, or a choice between one and nothing.
func (reader *clickActionReader) handler(expression *ast.Node) {
	expression = bareExpression(expression)
	switch {
	case ast.IsFunctionExpressionOrArrowFunction(expression):
		reader.function(expression)
	case ast.IsIdentifier(expression) || ast.IsPropertyAccessExpression(expression):
		written := reader.text(expression) + "(" + reader.reported + ")"
		reader.action.flips = reader.action.flips || reader.reported == "" && togglesByName.MatchString(written)
		reader.add(written)
	case ast.IsConditionalExpression(expression) || isConjunction(expression):
		reader.choice(expression, reader.handler)
	default:
		reader.expression(expression)
	}
}

func (reader *clickActionReader) function(function *ast.Node) {
	parameters := tsx.Parameters(function)
	defer func() { reader.refuseOtherParameters(parameters) }()
	if len(parameters) > 0 {
		// A pattern takes the event apart, which depends on what was activated.
		if reader.event = declaredIdentifier(parameters[0]); reader.event == "" {
			reader.unread = true
			return
		}
	}
	body := function.Body()
	if body == nil {
		reader.unread = true
	} else if ast.IsBlock(body) {
		reader.statements(tsx.Statements(body))
	} else {
		reader.expression(body)
	}
}

// refuseOtherParameters: what comes after the event is handed in by the caller, so the name is not the one outside.
func (reader *clickActionReader) refuseOtherParameters(parameters []*ast.Node) {
	written := strings.Join(append(slices.Clone(reader.calls), reader.action.asks...), ";")
	for _, parameter := range parameters[min(1, len(parameters)):] {
		name := declaredIdentifier(parameter)
		reader.unread = reader.unread || name == "" || usesName(written, name)
	}
}

// usesName is mentionsName that also sees a name behind a spread.
func usesName(code, name string) bool {
	return mentionsName(strings.ReplaceAll(code, "...", ","), name)
}

func (reader *clickActionReader) statements(statements []*ast.Node) {
	for index, statement := range statements {
		switch {
		case statement.Kind == ast.KindEmptyStatement:
		case ast.IsExpressionStatement(statement):
			reader.expression(statement.Expression())
		case ast.IsReturnStatement(statement) && index == len(statements)-1:
			if answer := statement.Expression(); answer != nil && answer.Kind != ast.KindTrueKeyword && answer.Kind != ast.KindFalseKeyword {
				reader.expression(answer)
			}
		case ast.IsVariableStatement(statement):
			reader.unread = reader.unread || !reader.namesTarget(statement)
		case ast.IsIfStatement(statement) && statement.AsIfStatement().ElseStatement == nil:
			reader.question(statement.AsIfStatement(), index == len(statements)-1)
		default:
			reader.unread = true
		}
	}
}

// namesTarget accepts `const target = event.target as Element`, which does nothing by itself.
func (reader *clickActionReader) namesTarget(statement *ast.Node) bool {
	for _, declared := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		name, value := declaredIdentifier(declared), bareExpression(declared.Initializer())
		if name == "" || value == nil || reader.event == "" || !slices.Contains([]string{reader.event + ".target", reader.event + ".currentTarget"}, reader.text(value)) {
			return false
		}
		reader.targets = append(reader.targets, name)
	}
	return true
}

// A click that ends a text selection is not meant for the row, and a key press never ends one.
var asksForSelection = regexp.MustCompile(`\bgetSelection\(`)
var asksForInnerControl = regexp.MustCompile(`^!.*\.closest\(`)

func (reader *clickActionReader) question(question *ast.IfStatement, isLast bool) {
	switch {
	// What ran before the question does not depend on its answer.
	case len(reader.calls) > 0:
		reader.unread = true
	case onlyLeaves(question):
		reader.leavesUnless(oppositeTerms(reader.source, question.Expression))
	case isLast:
		reader.action.asks = append(reader.action.asks, termsOf(reader.source, question.Expression)...)
		reader.statements(branchStatements(question))
	default:
		reader.unread = true
	}
}

// leavesUnless keeps the terms of an early return, except those about where the pointer went.
func (reader *clickActionReader) leavesUnless(terms []string) {
	for _, term := range terms {
		switch {
		case asksForSelection.MatchString(term):
		case asksForInnerControl.MatchString(term):
			reader.action.skipsButtons = reader.action.skipsButtons || strings.Contains(term, "button")
		default:
			reader.action.asks = append(reader.action.asks, term)
		}
	}
}

// choice reads `ready ? act : undefined` and `ready && act`.
func (reader *clickActionReader) choice(expression *ast.Node, read func(*ast.Node)) {
	if len(reader.calls) > 0 {
		reader.unread = true
		return
	}
	if isConjunction(expression) {
		reader.action.asks = append(reader.action.asks, termsOf(reader.source, expression.AsBinaryExpression().Left)...)
		read(expression.AsBinaryExpression().Right)
		return
	}
	either := expression.AsConditionalExpression()
	switch {
	case isNothing(either.WhenFalse):
		// A component always sends its event along, so asking for it asks nothing. A checkbox may send its state.
		if reader.reported != "" || reader.text(either.Condition) != "$event" {
			reader.action.asks = append(reader.action.asks, termsOf(reader.source, either.Condition)...)
		}
		read(either.WhenTrue)
	case isNothing(either.WhenTrue):
		reader.action.asks = append(reader.action.asks, oppositeTerms(reader.source, either.Condition)...)
		read(either.WhenFalse)
	default:
		reader.unread = true
	}
}

func (reader *clickActionReader) expression(expression *ast.Node) {
	expression = bareExpression(expression)
	switch {
	case ast.IsVoidExpression(expression) || ast.IsAwaitExpression(expression):
		reader.expression(expression.Expression())
	case ast.IsConditionalExpression(expression) || isConjunction(expression):
		reader.choice(expression, reader.expression)
	case ast.IsCallExpression(expression):
		reader.call(expression)
	case ast.IsBinaryExpression(expression) && expression.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken:
		written := reader.text(expression)
		target, value, _ := strings.Cut(written, "=")
		reader.action.flips = reader.action.flips || value == "!"+target
		reader.addOwn(written)
	default:
		reader.unread = true
	}
}

var ownEventCall = regexp.MustCompile(`^([\w$]+)\.(?:nativeEvent\.)?(?:stopPropagation|stopImmediatePropagation|preventDefault|currentTarget\.blur)\(\)$`)
var flippingUpdate = regexp.MustCompile(`^(?:[\w$]+\.)*set([A-Z][\w$]*)\(\(?([\w$]+)\)?=>!([\w$]+)\)$`)

var togglesByName = regexp.MustCompile(`^(?:[\w$]+\.)*(?:\w*(?i:toggle)\w*\(|\$?emit\(['"][\w:-]*(?i:toggle))`)

// A setter that is given the new state sets the same one however often it runs. Another function given `!open` may
// only turn the state around.
var givesOpposite = regexp.MustCompile(`[(,]!`)
var givesNewState = regexp.MustCompile(`[(,](?:true|false)[,)]|^(?:[\w$]+\.)*(?:set|on|handle|update|change)[A-Z][\w$]*\((?:[^()]*,)?!`)

func (reader *clickActionReader) call(call *ast.Node) {
	written := reader.text(call)
	if own := ownEventCall.FindStringSubmatch(written); own != nil && slices.Contains([]string{reader.event, "$event", "event"}, own[1]) {
		reader.action.stops = reader.action.stops || strings.Contains(written, "Propagation()")
		return
	}
	// `setOpen((open) => !open)` is `setOpen(!open)`, except that a second run takes it back.
	if update := flippingUpdate.FindStringSubmatch(written); update != nil && update[2] == update[3] {
		reader.action.flips = true
		written = written[:strings.IndexByte(written, '(')] + "(!" + strings.ToLower(update[1][:1]) + update[1][1:] + ")"
	}
	reader.action.flips = reader.action.flips || strings.Contains(written, "=>!") || (togglesByName.MatchString(written) || givesOpposite.MatchString(written)) && !givesNewState.MatchString(written)
	reader.addOwn(written)
}

var reportedValue = `(?:!!%s|Boolean\(%s\)|%s===?true|%s\.target\.checked|%s\.currentTarget\.checked|%s)`

// addOwn keeps a call that uses nothing of the event but the event as a whole, or the new state a checkbox reports.
func (reader *clickActionReader) addOwn(written string) {
	if reader.event != "" && usesName(written, reader.event) {
		given := strings.ReplaceAll(reportedValue, "%s", regexp.QuoteMeta(reader.event))
		replacement := reader.reported
		if replacement == "" {
			given, replacement = regexp.QuoteMeta(reader.event), eventMarker
		}
		written = regexp.MustCompile(`([(,])`+given+`([,)])`).ReplaceAllString(written, "${1}"+strings.ReplaceAll(replacement, "$", "$$")+"${2}")
		if usesName(written, reader.event) {
			reader.unread = true
			return
		}
	}
	reader.add(written)
}

func (reader *clickActionReader) add(written string) {
	reader.calls = append(reader.calls, written)
}

func (reader *clickActionReader) text(node *ast.Node) string {
	return compactCode(reader.source[node.Pos():node.End()])
}

// spacedText is a text in quotes, whose spaces are part of what the call is given.
var spacedText = regexp.MustCompile("'(?:[^'\\\\\\n]|\\\\.)*'|\"(?:[^\"\\\\\\n]|\\\\.)*\"|`(?:[^`\\\\]|\\\\.)*`")

func compactCode(code string) string {
	code = comment.ReplaceAllString(code, "")
	var kept strings.Builder
	from := 0
	for _, text := range spacedText.FindAllStringIndex(code, -1) {
		kept.WriteString(compactBetweenTexts(code[from:text[0]]))
		kept.WriteString(code[text[0]:text[1]])
		from = text[1]
	}
	kept.WriteString(compactBetweenTexts(code[from:]))
	return strings.ReplaceAll(kept.String(), ",)", ")")
}

func compactBetweenTexts(code string) string {
	return strings.ReplaceAll(strings.ReplaceAll(compact(code), "?.", "."), ".(", "(")
}

// termsOf splits a condition into the terms that all hold when it does.
func termsOf(source string, condition *ast.Node) []string {
	var terms []string
	for _, term := range conjuncts(condition) {
		if isNegation(term) {
			terms = append(terms, oppositeTerms(source, term.AsPrefixUnaryExpression().Operand)...)
			continue
		}
		terms = append(terms, renderTerm(source[term.Pos():term.End()]))
	}
	return terms
}

// oppositeTerms are the terms that all hold when the condition does not.
func oppositeTerms(source string, condition *ast.Node) []string {
	condition = bareExpression(condition)
	switch {
	case isNegation(condition):
		return termsOf(source, condition.AsPrefixUnaryExpression().Operand)
	case ast.IsBinaryExpression(condition) && condition.AsBinaryExpression().OperatorToken.Kind == ast.KindBarBarToken:
		either := condition.AsBinaryExpression()
		return append(oppositeTerms(source, either.Left), oppositeTerms(source, either.Right)...)
	}
	return []string{oppositeTerm(renderTerm(source[condition.Pos():condition.End()]))}
}

func isNegation(node *ast.Node) bool {
	return ast.IsPrefixUnaryExpression(node) && node.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
}

var asBoolean = regexp.MustCompile(`^(?:!!([\w$.]+)|Boolean\(([\w$.]+)\))$`)

// renderTerm writes one term of a condition the same way wherever it stands. A template reads a ref without `.value`.
func renderTerm(term string) string {
	term = strings.ReplaceAll(strings.ReplaceAll(compactCode(term), "===", "=="), "!==", "!=")
	return asBoolean.ReplaceAllString(term, "$1$2")
}

var comparison = regexp.MustCompile(`^([^=!<>&|?]+)([=!]=)([^=!<>&|?]+)$`)
var plainTerm = regexp.MustCompile(`^[\w$.]+(?:\([\w$.,'"]*\))?$`)

func oppositeTerm(term string) string {
	if positive, negative := strings.CutPrefix(term, "!"); negative && plainTerm.MatchString(positive) {
		return positive
	}
	if sides := comparison.FindStringSubmatch(term); sides != nil {
		opposite := "!="
		if sides[2] == "!=" {
			opposite = "=="
		}
		return sides[1] + opposite + sides[3]
	}
	if plainTerm.MatchString(term) {
		return "!" + term
	}
	return "!(" + term + ")"
}

// conditionTerms reads a condition that a template writes in a directive, false for one that does not parse.
func conditionTerms(condition string, holds bool) ([]string, bool) {
	source := "(" + condition + ")"
	file := parseCode(source, core.ScriptKindTSX)
	if file == nil {
		return nil, false
	}
	statements := tsx.Statements(file.AsNode())
	if len(statements) != 1 || !ast.IsExpressionStatement(statements[0]) {
		return nil, false
	}
	if holds {
		return termsOf(source, statements[0].Expression()), true
	}
	return oppositeTerms(source, statements[0].Expression()), true
}

var onlyCall = regexp.MustCompile(`^(?:this\.)?([\w$]+)\(\x00?\)$`)
var calledFunction = regexp.MustCompile(`^(?:this\.)?([\w$]+)\(`)

// clickActionsOf are the ways to read a handler: as it is written, and as the body of the only function it runs.
func clickActionsOf(element *template.MarkupElement, handler, state string, context *RuleContext) []*clickAction {
	written := readClickAction(handler, state)
	if written != nil && !isScriptFile(context.Document.File) && dependsOnTheElement(element, written, context) {
		return nil
	}
	if written != nil && reference.MatchString(strings.TrimSpace(handler)) {
		if readsItsElement(element, strings.TrimSpace(handler), context) {
			// The function may only ask whether a button inside was clicked.
			return followedAction(element, written, context)
		}
		called := onlyCall.FindStringSubmatch(written.calls)
		if called != nil {
			if function := functionNear(element, called[1], context); function != nil && len(tsx.Parameters(function)) > 0 {
				// Without the event the function may do something else.
				written.calls = strings.TrimSuffix(written.calls, ")") + eventMarker + ")"
			}
		}
	}
	if written == nil || slices.ContainsFunc(strings.Split(written.calls, ";"), func(call string) bool {
		called := calledFunction.FindStringSubmatch(call)
		// A function that looks at what was clicked does something else for another element.
		return called != nil && elementRead.MatchString(ownHandlerBody(element, called[1], context))
	}) {
		if written == nil || !onlyCall.MatchString(written.calls) {
			return nil
		}
		return followedAction(element, written, context)
	}
	followed := followedAction(element, written, context)
	written.flips = written.flips || slices.ContainsFunc(followed, func(action *clickAction) bool { return action.flips })
	return append([]*clickAction{written}, followed...)
}

// dependsOnTheElement: a page's own handler reads the element as `this` and what was clicked as `event`. A function that
// is handed the event counts only when its code shows that it does not look at the element.
func dependsOnTheElement(element *template.MarkupElement, action *clickAction, context *RuleContext) bool {
	written := strings.Join(append([]string{action.calls}, action.asks...), ";")
	if usesName(written, "event") || usesName(written, "this") {
		// In a component template both are ordinary names.
		isNative := strings.HasSuffix(context.Document.File, ".html") && nativeHandler.MatchString(writtenOpeningTag(element, context.Document))
		if isNative {
			return true
		}
	}
	return slices.ContainsFunc(strings.Split(action.calls, ";"), func(call string) bool {
		called := calledFunction.FindStringSubmatch(call)
		return strings.Contains(call, eventMarker) && (called == nil || ownHandlerBody(element, called[1], context) == "")
	})
}

var nativeHandler = regexp.MustCompile(`\son[a-z]+\s*=`)

func followedAction(element *template.MarkupElement, written *clickAction, context *RuleContext) []*clickAction {
	called := onlyCall.FindStringSubmatch(written.calls)
	if called == nil {
		return nil
	}
	function := functionNear(element, called[1], context)
	if function == nil {
		return nil
	}
	followed := readFunctionAction(ast.GetSourceFileOfNode(function).Text(), function)
	if followed == nil || slices.ContainsFunc(namesHidingFrom(element, function, context), func(name string) bool {
		return usesName(strings.Join(append([]string{followed.calls}, followed.asks...), ";"), name)
	}) {
		return nil
	}
	followed.followed = true
	followed.stops = followed.stops || written.stops
	followed.asks = append(slices.Clone(written.asks), followed.asks...)
	return []*clickAction{followed}
}

// namesHidingFrom are the names a loop around the element hands out, which mean something else in a function declared
// outside that loop.
func namesHidingFrom(element *template.MarkupElement, function *ast.Node, context *RuleContext) []string {
	var names []string
	if !isScriptFile(context.Document.File) {
		for _, step := range append(slices.Clone(context.Ancestors), element) {
			names = append(names, loopNames(step, context.Document)...)
		}
		return names
	}
	for node := jsxNodes(context)[offsetOf(element, context.Document)]; node != nil; node = node.Parent {
		if node.Pos() <= function.Pos() && function.End() <= node.End() {
			return names
		}
		if ast.IsFunctionLike(node) {
			names = append(names, boundNames(node)...)
		}
	}
	return names
}

// functionNear is the function the name stands for at the element: the only one of that name in the script, or, when
// several components of the file declare it, the one declared in the component around the element.
func functionNear(element *template.MarkupElement, name string, context *RuleContext) *ast.Node {
	code := codeOf(context)
	if len(code.assigned[name]) > 0 {
		return nil
	}
	declared := append(slices.Clone(code.variables[name]), code.members[name]...)
	if isScriptFile(context.Document.File) && len(declared) > 1 {
		start := offsetOf(element, context.Document)
		declared = slices.DeleteFunc(declared, func(declaration *ast.Node) bool {
			owner := ast.FindAncestor(declaration.Parent, ast.IsFunctionLike)
			return owner == nil || start < owner.Pos() || start >= owner.End()
		})
	}
	return functionOf(declared)
}
