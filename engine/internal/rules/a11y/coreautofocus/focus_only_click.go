package coreautofocus

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// focusesTabStop accepts a handler that, apart from guards, only moves focus to elements this file shows to be Tab
// stops. It reads the handler's syntax, so a call that merely has "focus" in its name does not count.
func focusesTabStop(element *template.MarkupElement, context *RuleContext) bool {
	click := template.AttributeNamed(element, "onclick")
	handler := handlerSource(context.Document, click)
	if handler == "" || !mentionsFocus(handler, context) || hasOtherClick(element, click) {
		return false
	}
	code := codeOf(context)
	if !code.parsed {
		return false
	}
	reader := &focusReader{code: code, inTemplate: click.HandlerText == "", values: map[string]*ast.Node{}}
	return reader.runs(handler) && len(reader.targets) > 0 &&
		!slices.ContainsFunc(reader.targets, func(target focusTarget) bool { return !isBoundToTabStop(target, context) })
}

// hasOtherClick finds a second handler, such as `@click` beside `@click.self`, or Svelte's bare `on:click` that hands the
// click to the parent component.
func hasOtherClick(element *template.MarkupElement, click *template.MarkupAttribute) bool {
	return slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		return attribute != click && attribute.Name == "onclick"
	})
}

// mentionsFocus keeps the script from being parsed for the many handlers that have nothing to do with focus.
func mentionsFocus(handler string, context *RuleContext) bool {
	return strings.Contains(handler, "focus") || strings.Contains(handler, "Focus") || strings.Contains(namedBody(context, handler), "focus")
}

// focusTarget is what a handler focuses: a name written as `inputRef`, `this.input` or `$refs.input`, an element id, or
// the editor object that an editor component draws.
type focusTarget struct {
	kind focusTargetKind
	name string
}

type focusTargetKind int

const (
	focusedRef focusTargetKind = iota
	focusedID
	// An id written as text rather than held in a variable.
	focusedLiteralID
	focusedEditor
)

// focusReader follows a click handler through the functions it calls and collects what they focus.
type focusReader struct {
	code       *componentCode
	inTemplate bool
	// values are the constants and parameters of the function being read; nil for one whose value is not known.
	values  map[string]*ast.Node
	reading []*ast.Node
	targets []focusTarget
}

// runs reports that the handler does nothing but move focus.
func (reader *focusReader) runs(handler string) bool {
	file := parseCode(handler, core.ScriptKindTSX)
	if file == nil {
		return false
	}
	return !slices.ContainsFunc(tsx.Statements(file.AsNode()), func(statement *ast.Node) bool {
		if ast.IsExpressionStatement(statement) {
			if function := reader.namedFunction(bareExpression(statement.Expression())); function != nil {
				return !reader.functionOnlyFocuses(function)
			}
		}
		return !reader.statementOnlyFocuses(statement)
	})
}

// namedFunction is the function an expression names or writes in place, nil for any other expression.
func (reader *focusReader) namedFunction(expression *ast.Node) *ast.Node {
	switch {
	case ast.IsIdentifier(expression):
		if function := functionOf(reader.code.variables[expression.Text()]); function != nil {
			return function
		}
		// A template names the component's methods without `this`.
		if reader.inTemplate && len(reader.reading) == 0 && len(reader.code.variables[expression.Text()]) == 0 {
			return functionOf(reader.code.members[expression.Text()])
		}
		return nil
	case ast.IsPropertyAccessExpression(expression) && expression.Expression().Kind == ast.KindThisKeyword && reader.code.classes <= 1:
		return reader.code.method(expression.Name().Text())
	}
	return memoizedFunction(expression)
}

func (reader *focusReader) functionOnlyFocuses(function *ast.Node) bool {
	body := function.Body()
	if body == nil || slices.Contains(reader.reading, function) {
		return false
	}
	outer := reader.values
	reader.reading, reader.values = append(reader.reading, function), map[string]*ast.Node{}
	defer func() { reader.reading, reader.values = reader.reading[:len(reader.reading)-1], outer }()
	for _, parameter := range tsx.Parameters(function) {
		if !onlyReads(parameter) {
			return false
		}
		reader.hold(parameter.Name(), nil)
	}
	if ast.IsBlock(body) {
		return reader.statementOnlyFocuses(body)
	}
	return reader.expressionOnlyFocuses(body)
}

func (reader *focusReader) statementOnlyFocuses(statement *ast.Node) bool {
	switch {
	case statement == nil || statement.Kind == ast.KindEmptyStatement:
		return true
	case ast.IsBlock(statement):
		return !slices.ContainsFunc(tsx.Statements(statement), func(inner *ast.Node) bool { return !reader.statementOnlyFocuses(inner) })
	case ast.IsIfStatement(statement):
		branch := statement.AsIfStatement()
		return reader.onlyAsks(branch.Expression) && reader.statementOnlyFocuses(branch.ThenStatement) && reader.statementOnlyFocuses(branch.ElseStatement)
	case ast.IsReturnStatement(statement):
		return statement.Expression() == nil || reader.expressionOnlyFocuses(statement.Expression())
	case ast.IsExpressionStatement(statement):
		return reader.expressionOnlyFocuses(statement.Expression())
	case ast.IsVariableStatement(statement):
		return reader.readsConstants(statement)
	}
	return false
}

// readsConstants notes what each variable holds, so that `const input = ref.current; input.focus()` is followed. A
// `let` keeps its value too, because a handler that assigns anything is refused.
func (reader *focusReader) readsConstants(statement *ast.Node) bool {
	list := statement.AsVariableStatement().DeclarationList
	for _, declaration := range list.AsVariableDeclarationList().Declarations.Nodes {
		if !onlyReads(declaration) {
			return false
		}
		reader.hold(declaration.Name(), bareExpression(declaration.Initializer()))
	}
	return true
}

// hold notes the value of a name. The value stays unknown for a destructured name and for one declared twice.
func (reader *focusReader) hold(name, value *ast.Node) {
	if !ast.IsIdentifier(name) || reader.isLocal(name.Text()) {
		value = nil
	}
	for _, bound := range coresyntaxast.BindingNames(name, nil).Values() {
		reader.values[bound] = value
	}
}

func (reader *focusReader) expressionOnlyFocuses(expression *ast.Node) bool {
	expression = bareExpression(expression)
	switch {
	case ast.IsVoidExpression(expression):
		return reader.expressionOnlyFocuses(expression.Expression())
	case ast.IsAwaitExpression(expression):
		return reader.postpones(bareExpression(expression.Expression())) && reader.expressionOnlyFocuses(expression.Expression())
	case ast.IsConditionalExpression(expression):
		choice := expression.AsConditionalExpression()
		return reader.onlyAsks(choice.Condition) && reader.expressionOnlyFocuses(choice.WhenTrue) && reader.expressionOnlyFocuses(choice.WhenFalse)
	case ast.IsBinaryExpression(expression) && expression.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken:
		return reader.onlyAsks(expression.AsBinaryExpression().Left) && reader.expressionOnlyFocuses(expression.AsBinaryExpression().Right)
	case ast.IsCallExpression(expression):
		return reader.callOnlyFocuses(expression)
	}
	return onlyReads(expression)
}

// These keep a click from travelling or from its default, which is nothing a keyboard user misses.
var eventCalls = map[string]bool{"preventDefault": true, "stopPropagation": true, "stopImmediatePropagation": true}

func (reader *focusReader) callOnlyFocuses(call *ast.Node) bool {
	if reader.postpones(call) {
		return reader.postponedOnlyFocuses(call)
	}
	if slices.ContainsFunc(tsx.Arguments(call), func(argument *ast.Node) bool { return !onlyReads(argument) }) {
		return false
	}
	callee := bareExpression(call.Expression())
	if function := reader.namedFunction(callee); function != nil {
		return reader.functionOnlyFocuses(function)
	}
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	if eventCalls[callee.Name().Text()] {
		return true
	}
	target, found := reader.focusedBy(callee)
	if found {
		reader.targets = append(reader.targets, target)
	}
	return found
}

// focusedBy reads `x.focus()`, and `editor.commands.focus()` or `editor.chain().focus().run()` of a Tiptap editor.
func (reader *focusReader) focusedBy(callee *ast.Node) (focusTarget, bool) {
	owner := bareExpression(callee.Expression())
	switch callee.Name().Text() {
	case "run":
		if !ast.IsCallExpression(owner) || calledName(owner) != "focus" {
			return focusTarget{}, false
		}
		chain := bareExpression(bareExpression(owner.Expression()).Expression())
		if chain == nil || !ast.IsCallExpression(chain) || calledName(chain) != "chain" ||
			slices.ContainsFunc(tsx.Arguments(owner), func(argument *ast.Node) bool { return !onlyReads(argument) }) {
			return focusTarget{}, false
		}
		return reader.editorTarget(bareExpression(chain.Expression()))
	case "focus":
		if ast.IsPropertyAccessExpression(owner) && owner.Name().Text() == "commands" {
			return reader.editorTarget(owner)
		}
		return reader.target(owner)
	}
	return focusTarget{}, false
}

// editorTarget is the editor whose member (`commands` or `chain`) the expression reads.
func (reader *focusReader) editorTarget(member *ast.Node) (focusTarget, bool) {
	if !ast.IsPropertyAccessExpression(member) {
		return focusTarget{}, false
	}
	target, found := reader.target(member.Expression())
	target.kind = focusedEditor
	return target, found
}

// target is the element an expression names, without the wrappers that frameworks put around it.
func (reader *focusReader) target(expression *ast.Node) (focusTarget, bool) {
	expression = bareExpression(expression)
	if ast.IsIdentifier(expression) {
		if value, local := reader.values[expression.Text()]; local {
			if value == nil {
				return focusTarget{}, false
			}
			// A constant cannot name itself, so this ends.
			return reader.target(value)
		}
	}
	if ast.IsCallExpression(expression) {
		return reader.lookedUp(expression)
	}
	name := referencePath(expression)
	if !reader.namesOneThing(name) {
		return focusTarget{}, false
	}
	return focusTarget{focusedRef, reader.boundName(name)}, true
}

// namesOneThing leaves out a name whose value is not known, and one declared twice: two components in one file can each
// have an `inputRef`, and two classes a `this.input`, and the markup does not show whose is whose.
func (reader *focusReader) namesOneThing(name string) bool {
	owner, _, _ := strings.Cut(name, ".")
	if owner == "this" && reader.code.classes > 1 {
		return false
	}
	return owner != "" && !reader.isLocal(owner) && len(reader.code.variables[owner]) <= 1
}

func (reader *focusReader) isLocal(name string) bool {
	_, local := reader.values[name]
	return local
}

// boundName writes a name the way the markup binds it.
func (reader *focusReader) boundName(name string) string {
	name = strings.TrimPrefix(name, "this.$refs.")
	// React's string refs.
	name = strings.TrimPrefix(name, "this.refs.")
	name = strings.TrimPrefix(name, "$refs.")
	if member, isMember := strings.CutPrefix(name, "this."); isMember {
		if queried := queriedReference(reader.code.members[member]); queried != "" {
			return queried
		}
		if reader.inTemplate {
			return member
		}
		return name
	}
	if queried := queriedReference(reader.code.variables[name]); queried != "" {
		return queried
	}
	return name
}

// lookedUp reads `document.getElementById(id)` and an Angular signal query such as `this.area()`.
func (reader *focusReader) lookedUp(call *ast.Node) (focusTarget, bool) {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return reader.queriedBySignal(call)
	}
	if len(arguments) != 1 || calledName(call) != "getElementById" || referencePath(call.Expression()) != "document.getElementById" {
		return focusTarget{}, false
	}
	id := bareExpression(arguments[0])
	if ast.IsStringLiteralLike(id) {
		return focusTarget{focusedLiteralID, id.Text()}, true
	}
	name := referencePath(id)
	return focusTarget{focusedID, name}, reader.namesOneThing(name)
}

func (reader *focusReader) queriedBySignal(call *ast.Node) (focusTarget, bool) {
	member, isMember := strings.CutPrefix(referencePath(call.Expression()), "this.")
	if !isMember || !reader.namesOneThing("this") {
		return focusTarget{}, false
	}
	queried := queriedReference(reader.code.members[member])
	return focusTarget{focusedRef, queried}, queried != ""
}

// Calls that only look at the event, the page or a string.
var readingCalls = map[string]bool{
	"closest": true, "contains": true, "matches": true, "querySelector": true, "getElementById": true, "hasAttribute": true,
	"getAttribute": true, "getSelection": true, "toString": true, "includes": true, "startsWith": true, "endsWith": true,
	"toLowerCase": true, "toUpperCase": true, "composedPath": true, "hasFocus": true, "Boolean": true,
}

// onlyReads reports that evaluating the code changes nothing.
func onlyReads(code *ast.Node) bool {
	reads := true
	relmisc.WalkNodes(code, func(node *ast.Node) bool {
		if changesSomething(node) {
			reads = false
		}
		return !reads
	}, nil)
	return reads
}

func changesSomething(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindBinaryExpression:
		return ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind)
	case ast.KindPrefixUnaryExpression:
		operator := node.AsPrefixUnaryExpression().Operator
		return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
	case ast.KindPostfixUnaryExpression, ast.KindDeleteExpression, ast.KindNewExpression, ast.KindAwaitExpression,
		ast.KindYieldExpression, ast.KindTaggedTemplateExpression, ast.KindVoidExpression:
		return true
	case ast.KindCallExpression:
		return !readingCalls[calledName(node)]
	}
	return false
}
