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

// A delegating handler is written in many ways: it looks the control up, walks up from what was clicked, asks for a tag
// or a data attribute, and leaves early or acts in a branch. This reads the handler statement by statement and keeps
// what it does for a click that hit no native button or link.

// delegatedClick says why the click handler gives the element no action of its own, "" when it may have one.
func delegatedClick(element *template.MarkupElement, context *RuleContext) string {
	function, place, code := clickFunction(element, context)
	if function == nil || function.Body() == nil {
		return ""
	}
	reader := newClickReader(function, code, controlFinder{element: element, context: context})
	if parameters := function.Parameters(); place < len(parameters) {
		reader.event = declaredIdentifier(parameters[place])
	}
	reader.function(function)
	switch {
	case reader.unread:
		return ""
	case len(reader.actions) > 0:
		if holdsContent(element) && !slices.ContainsFunc(reader.actions, func(action unservedAct) bool { return !action.besideContent || !emptiesSelection(action.code) }) {
			return "The click only drops the selection when it lands beside the content of this area, which is no control of its own."
		}
		return ""
	case reader.served:
		return "The handler acts only when the click landed on a native button or link inside, which a keyboard already activates."
	case reader.stops:
		return "The handler only blocks the click, so it gives the element no action of its own."
	}
	return ""
}

func holdsContent(element *template.MarkupElement) bool {
	return layoutTags[element.TagName] && len(element.Children) > 0
}

// What a handler has to mention to look at the click at all.
var looksAtClick = regexp.MustCompile(`\.(?:target|srcElement|composedPath|stopPropagation)\b`)

// A handler that leaves the look at the click to a function, `(event) => openLinkOf(event)`.
var handsClickOn = regexp.MustCompile(`^\(?\s*[\w$]+\s*(?::[^()=]*)?\)?\s*=>[^;]*\(\s*(?:e|ev|evt|event)\s*[,)]`)

var callWithEvent = regexp.MustCompile(`^(?:this\.)?([A-Za-z_$][\w$]*)\(([^()]*)\)$`)

// clickFunction is the function a click runs, the place of the event among its parameters and the module it stands in,
// nil when the function is not declared once.
func clickFunction(element *template.MarkupElement, context *RuleContext) (function *ast.Node, place int, module *componentCode) {
	document := context.Document
	if name, place := namedClickHandler(element, document); name != "" {
		if !fileLooksAtClick(context) {
			return nil, 0, nil
		}
		if function := codeOf(context).settledFunction(name); function != nil {
			return function, place, codeOf(context)
		}
		function, module := madeHandler(name, "", context)
		return function, 0, module
	}
	handler := handlerSource(document, template.AttributeNamed(element, "onclick"))
	if function, module := madeHandler("", handler, context); function != nil {
		return function, 0, module
	}
	if !looksAtClick.MatchString(handler) && !handsClickOn.MatchString(handler) || !strings.Contains(handler, "=>") && !strings.Contains(handler, "function") {
		return nil, 0, nil
	}
	file := parseCode("("+handler+")", core.ScriptKindTSX)
	if file == nil {
		return nil, 0, nil
	}
	statements := tsx.Statements(file.AsNode())
	if len(statements) != 1 || !ast.IsExpressionStatement(statements[0]) {
		return nil, 0, nil
	}
	return offeredFunction(statements[0].Expression()), 0, codeOf(context)
}

type looksAtClickKey struct{}

// fileLooksAtClick is asked for every click with a named handler, so the file is searched once.
func fileLooksAtClick(context *RuleContext) bool {
	return context.Document.Memo(looksAtClickKey{}, func() any {
		return looksAtClick.MatchString(context.Document.Text) || looksAtClick.MatchString(ComponentScript(context))
	}).(bool)
}

// namedClickHandler also reads the call a template makes, `pick(row, $event)`.
func namedClickHandler(element *template.MarkupElement, document *template.MarkupDocument) (name string, place int) {
	if name := delegatedHandlerName(element, document); name != "" {
		return name, 0
	}
	call := callWithEvent.FindStringSubmatch(strings.TrimSpace(handlerSource(document, template.AttributeNamed(element, "onclick"))))
	if call == nil {
		return "", 0
	}
	place = slices.IndexFunc(strings.Split(call[2], ","), func(argument string) bool { return strings.TrimSpace(argument) == "$event" })
	if place < 0 {
		return "", 0
	}
	return call[1], place
}

// offeredFunction steps over `ready && handler` and `ready ? handler : undefined`, which give the element the handler
// or none at all.
func offeredFunction(value *ast.Node) *ast.Node {
	value = bareExpression(value)
	switch {
	case ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken:
		return offeredFunction(value.AsBinaryExpression().Right)
	case ast.IsConditionalExpression(value) && isNothing(value.AsConditionalExpression().WhenFalse):
		return offeredFunction(value.AsConditionalExpression().WhenTrue)
	}
	return memoizedFunction(value)
}

func isNothing(value *ast.Node) bool {
	value = bareExpression(value)
	return value != nil && (value.Kind == ast.KindNullKeyword || value.Kind == ast.KindFalseKeyword || isUndefined(value))
}

func isUndefined(value *ast.Node) bool {
	return ast.IsIdentifier(value) && value.Text() == "undefined"
}

// flow is what a statement means for those after it.
type flow int

const (
	// goesOn: the next statement runs for any click.
	goesOn flow = iota
	// leaves: nothing after it runs.
	leaves
	// onlyForControls: what follows runs only for a click on a control.
	onlyForControls
)

// unservedAct is something the handler does for a click that hit no control.
type unservedAct struct {
	code *ast.Node
	// besideContent: it runs only for a click that missed what the element holds.
	besideContent bool
}

// clickReader follows one handler.
type clickReader struct {
	controls controlFinder
	event    string
	// code is the module whose names the handler uses.
	code *componentCode
	clickNames
	helpers helperReadings
	// depth counts the helpers around the one being read.
	depth int
	// actions are what the handler does for a click that hit no control.
	actions []unservedAct
	// besideContent: the code being read runs only for a click that missed the content.
	besideContent bool
	// served: something runs only for a control.
	served bool
	// answersOthers: the function can also answer yes to a click that hit no control.
	answersOthers bool
	stops         bool
	unread        bool
}

func (reader *clickReader) acts(code *ast.Node) {
	reader.actions = append(reader.actions, unservedAct{code, reader.besideContent})
}

func (reader *clickReader) sequence(statements []*ast.Node) flow {
	for _, statement := range statements {
		if next := reader.statement(statement); next != goesOn {
			return next
		}
	}
	return goesOn
}

func (reader *clickReader) statement(statement *ast.Node) flow {
	switch {
	case statement == nil || statement.Kind == ast.KindEmptyStatement:
	case ast.IsBlock(statement):
		return reader.sequence(tsx.Statements(statement))
	case ast.IsVariableStatement(statement):
		reader.declarations(statement.AsVariableStatement().DeclarationList)
	case ast.IsExpressionStatement(statement):
		reader.expression(statement.Expression())
	case ast.IsReturnStatement(statement):
		reader.returned(statement.Expression())
		return leaves
	case ast.IsIfStatement(statement):
		return reader.branch(statement.AsIfStatement())
	case ast.IsWhileStatement(statement):
		reader.loop(statement.AsWhileStatement().Expression, statement.AsWhileStatement().Statement, nil)
	case ast.IsForStatement(statement):
		walk := statement.AsForStatement()
		if walk.Initializer != nil && ast.IsVariableDeclarationList(walk.Initializer) {
			reader.declarations(walk.Initializer)
		}
		reader.loop(walk.Condition, walk.Statement, walk.Incrementor)
	default:
		reader.unread = true
	}
	return goesOn
}

func (reader *clickReader) declarations(list *ast.Node) {
	for _, declaration := range list.AsVariableDeclarationList().Declarations.Nodes {
		value := declaration.Initializer()
		if value != nil && !reader.onlyAnswers(value) {
			reader.acts(value)
		}
		if name := declaredIdentifier(declaration); name != "" {
			reader.name(name, value)
		}
	}
}

func (reader *clickReader) name(name string, value *ast.Node) {
	nothing := value == nil || value.Kind == ast.KindNullKeyword || isUndefined(value)
	reader.absent[name] = reader.absentAs(value)
	reader.found[name] = nothing || reader.given(value)
	reader.clicked[name] = !reader.found[name] && reader.isClicked(value)
}

// loop reads the walk up from what was clicked. A guard inside it says nothing about what follows the loop, and a name
// that loses its control in one round was read wrongly for the next.
func (reader *clickReader) loop(condition, body, step *ast.Node) {
	before := reader.clickNames.copied()
	reader.unread = reader.unread || condition != nil && !reader.onlyAnswers(condition)
	if reader.statement(body) == onlyForControls {
		reader.unread = true
	}
	reader.expression(step)
	reader.unread = reader.unread || reader.lostControl(before)
	reader.keepShared(before)
}

func (reader *clickReader) branch(branch *ast.IfStatement) flow {
	condition := branch.Expression
	if !reader.onlyAnswers(condition) {
		reader.acts(condition)
		return goesOn
	}
	if reader.findsAround(branch) {
		return goesOn
	}
	before := reader.clickNames.copied()
	defer func() { reader.keepShared(before) }()
	outer := reader.besideContent
	defer func() {
		reader.besideContent = outer || endsWithReturn(branch.ThenStatement) && reader.hitsContent(condition)
	}()
	if reader.given(condition) {
		reader.served = true
		if reader.statement(branch.ElseStatement) == leaves {
			return onlyForControls
		}
		return goesOn
	}
	reader.besideContent = outer || reader.missesContent(condition)
	taken := reader.statement(branch.ThenStatement)
	reader.besideContent = outer
	if reader.missing(condition) {
		reader.served = true
		if taken == leaves {
			return onlyForControls
		}
		return goesOn
	}
	reader.keepShared(before)
	if other := reader.statement(branch.ElseStatement); taken == other {
		return taken
	}
	return goesOn
}

func endsWithReturn(statement *ast.Node) bool {
	if ast.IsBlock(statement) {
		statements := tsx.Statements(statement)
		return len(statements) > 0 && endsWithReturn(statements[len(statements)-1])
	}
	return ast.IsReturnStatement(statement)
}

// findsAround reads `if (!target.matches(selector)) target = target.closest(selector)`: after it the name holds what the
// selector finds, or nothing.
func (reader *clickReader) findsAround(branch *ast.IfStatement) bool {
	test := bareExpression(branch.Expression)
	if branch.ElseStatement != nil || !ast.IsPrefixUnaryExpression(test) || test.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken ||
		!reader.given(test.AsPrefixUnaryExpression().Operand) {
		return false
	}
	statement := branch.ThenStatement
	if ast.IsBlock(statement) && len(tsx.Statements(statement)) == 1 {
		statement = tsx.Statements(statement)[0]
	}
	if !ast.IsExpressionStatement(statement) || !ast.IsBinaryExpression(statement.Expression()) {
		return false
	}
	assignment := statement.Expression().AsBinaryExpression()
	matched := bareExpression(test.AsPrefixUnaryExpression().Operand)
	if assignment.OperatorToken.Kind != ast.KindEqualsToken || !ast.IsIdentifier(assignment.Left) || !reader.given(assignment.Right) ||
		!ast.IsCallExpression(matched) || calledName(matched) != "matches" || referencePath(calledOn(matched)) != assignment.Left.Text() {
		return false
	}
	reader.found[assignment.Left.Text()] = true
	reader.absent[assignment.Left.Text()] = reader.absentAs(assignment.Right)
	return true
}

func (reader *clickReader) expression(expression *ast.Node) {
	expression = bareExpression(expression)
	switch {
	case expression == nil || reader.onlyHandlesEvent(expression):
	case ast.IsVoidExpression(expression):
		reader.expression(expression.Expression())
	case ast.IsBinaryExpression(expression):
		reader.operation(expression)
	case ast.IsConditionalExpression(expression):
		reader.choice(expression.AsConditionalExpression())
	case !reader.onlyAnswers(expression):
		reader.acts(expression)
	default:
		reader.served = reader.served || reader.helper(expression).served
	}
}

func (reader *clickReader) operation(expression *ast.Node) {
	operation := expression.AsBinaryExpression()
	switch operation.OperatorToken.Kind {
	case ast.KindEqualsToken:
		if ast.IsIdentifier(operation.Left) && reader.onlyAnswers(operation.Right) && (reader.clicked[operation.Left.Text()] || reader.found[operation.Left.Text()]) {
			reader.name(operation.Left.Text(), operation.Right)
			return
		}
		reader.acts(expression)
	case ast.KindAmpersandAmpersandToken:
		if !reader.onlyAnswers(operation.Left) {
			reader.acts(expression)
			return
		}
		if reader.given(operation.Left) {
			reader.served = true
			return
		}
		outer, before := reader.besideContent, reader.clickNames.copied()
		reader.besideContent = outer || reader.missesContent(operation.Left)
		reader.expression(operation.Right)
		reader.besideContent = outer
		reader.keepShared(before)
	default:
		if !reader.onlyAnswers(expression) {
			reader.acts(expression)
			return
		}
		tsx.ForEachDescendant(expression, func(node *ast.Node) {
			reader.served = reader.served || reader.helper(node).served
		})
	}
}

func (reader *clickReader) choice(choice *ast.ConditionalExpression) {
	before := reader.clickNames.copied()
	defer func() { reader.keepShared(before) }()
	switch {
	case !reader.onlyAnswers(choice.Condition):
		reader.acts(choice.Condition)
	case reader.given(choice.Condition):
		reader.served = true
		reader.expression(choice.WhenFalse)
	default:
		reader.expression(choice.WhenTrue)
		reader.keepShared(before)
		reader.expression(choice.WhenFalse)
	}
}

var eventMethods = map[string]bool{"stopPropagation": true, "stopImmediatePropagation": true, "preventDefault": true}

func (reader *clickReader) onlyHandlesEvent(expression *ast.Node) bool {
	// `event.stopPropagation(save())` does more than handle the event.
	if !ast.IsCallExpression(expression) || slices.ContainsFunc(tsx.Arguments(expression), func(argument *ast.Node) bool { return !reader.onlyAnswers(argument) }) {
		return false
	}
	receiver := referencePath(calledOn(expression))
	if receiver == "console" {
		return true
	}
	if receiver == "" || receiver != reader.event || !eventMethods[calledName(expression)] {
		return false
	}
	reader.stops = true
	return true
}

// calledOn is what a method is called on, nil for a plain function.
func calledOn(call *ast.Node) *ast.Node {
	if callee := bareExpression(call.Expression()); ast.IsPropertyAccessExpression(callee) {
		return bareExpression(callee.Expression())
	}
	return nil
}
