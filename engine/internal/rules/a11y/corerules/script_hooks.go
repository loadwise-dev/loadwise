package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// How a script finds one element, and the shorthands it makes for that.

var classSelector = regexp.MustCompile(`^(?:button)?(\.[\w-]+)$`)
var idSelector = regexp.MustCompile(`^(?:button)?(#[\w-]+)$`)

// selectorHook reads a selector that names one id, one class or the bare tag.
func selectorHook(selector string) string {
	if selector == "button" {
		return selector
	}
	for _, pattern := range []*regexp.Regexp{idSelector, classSelector} {
		if found := pattern.FindStringSubmatch(selector); found != nil {
			return found[1]
		}
	}
	return ""
}

func lookupHook(method, argument string) string {
	switch {
	case argument == "":
		return ""
	case method == "getElementById":
		return "#" + argument
	case method == "querySelector":
		return selectorHook(argument)
	}
	return ""
}

// documentLookup splits `document.getElementById(x)` into the method and `x`.
func documentLookup(expression *ast.Node) (method string, argument *ast.Node) {
	if expression == nil || !ast.IsCallExpression(expression) {
		return "", nil
	}
	call := expression.AsCallExpression()
	if !ast.IsPropertyAccessExpression(call.Expression) || len(call.Arguments.Nodes) != 1 {
		return "", nil
	}
	receiver := call.Expression.AsPropertyAccessExpression().Expression
	if !ast.IsIdentifier(receiver) || receiver.Text() != "document" {
		return "", nil
	}
	return scriptCalledName(call), call.Arguments.Nodes[0]
}

// lookedUpID is the id that `document.getElementById("save")` or `document.querySelector("#save")` asks for.
func lookedUpID(expression *ast.Node) string {
	method, argument := documentLookup(expression)
	if argument == nil {
		return ""
	}
	id, found := strings.CutPrefix(lookupHook(method, literalText(argument)), "#")
	if !found {
		return ""
	}
	return id
}

// lookedUp reads `document.getElementById("save")`, `document.querySelector(".save")` and a shorthand of either.
func (reading *scriptReading) lookedUp(expression *ast.Node) string {
	if method, argument := documentLookup(expression); argument != nil {
		return lookupHook(method, literalText(argument))
	}
	if expression == nil || !ast.IsCallExpression(expression) {
		return ""
	}
	call := expression.AsCallExpression()
	if !ast.IsIdentifier(call.Expression) || len(call.Arguments.Nodes) != 1 || !reading.isConstant(call.Expression.Text()) {
		return ""
	}
	return lookupHook(reading.helpers.lookups[call.Expression.Text()], literalText(call.Arguments.Nodes[0]))
}

// isConstant is true for a name that means one thing in the whole script.
func (reading *scriptReading) isConstant(name string) bool {
	return reading.bindings[name] == 1 && !reading.reassigned[name]
}

// scriptHelpers are functions such as `el = (id) => document.getElementById(id)` and
// `setText = (selector, text) => { document.querySelector(selector).textContent = text }`.
type scriptHelpers struct {
	// lookups is the document method behind each lookup shorthand.
	lookups map[string]string
	writers map[string]textWriter
	calls   []*ast.Node
}

// textWriter takes the element from its first parameter and the name from its second.
type textWriter struct{ method, slot string }

func newScriptHelpers() scriptHelpers {
	return scriptHelpers{lookups: map[string]string{}, writers: map[string]textWriter{}}
}

func (helpers *scriptHelpers) index(name string, declaration *ast.Node) {
	function := declaration
	if ast.IsVariableDeclaration(declaration) {
		function = declaration.AsVariableDeclaration().Initializer
	}
	if function == nil || !ast.IsFunctionLike(function) {
		return
	}
	parameters := function.Parameters()
	result := onlyExpression(function.Body())
	if len(parameters) == 0 || result == nil {
		return
	}
	if method, argument := documentLookup(result); argument != nil && len(parameters) == 1 && isUseOf(argument, parameters[0]) {
		helpers.lookups[name] = method
		return
	}
	if len(parameters) != 2 || !ast.IsBinaryExpression(result) || result.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return
	}
	binary := result.AsBinaryExpression()
	if !ast.IsPropertyAccessExpression(binary.Left) || !isUseOf(binary.Right, parameters[1]) {
		return
	}
	slot, naming := propertySlots[binary.Left.Name().Text()]
	method, argument := documentLookup(binary.Left.AsPropertyAccessExpression().Expression)
	if naming && argument != nil && isUseOf(argument, parameters[0]) {
		helpers.writers[name] = textWriter{method, slot}
	}
}

// onlyExpression is what a function of one expression or one statement does.
func onlyExpression(body *ast.Node) *ast.Node {
	if body == nil || !ast.IsBlock(body) {
		return body
	}
	statements := body.Statements()
	if len(statements) != 1 {
		return nil
	}
	switch statements[0].Kind {
	case ast.KindReturnStatement, ast.KindExpressionStatement:
		return statements[0].Expression()
	}
	return nil
}

func isUseOf(expression, parameter *ast.Node) bool {
	name := parameter.Name()
	return ast.IsIdentifier(expression) && name != nil && ast.IsIdentifier(name) && expression.Text() == name.Text()
}

// addHelperWrites turns each call of a writing shorthand into the write it does.
func (reading *scriptReading) addHelperWrites() {
	for _, node := range reading.helpers.calls {
		call := node.AsCallExpression()
		name := call.Expression.Text()
		writer, known := reading.helpers.writers[name]
		if !known || !reading.isConstant(name) || len(call.Arguments.Nodes) != 2 {
			continue
		}
		target := call.Arguments.Nodes[0]
		reading.helperHooks[target] = lookupHook(writer.method, literalText(target))
		reading.writes = append(reading.writes, nameWrite{node, target, call.Arguments.Nodes[1], writer.slot})
	}
}

// isHandshake is true for the listener of the one message that connects a framed page: it takes the port that the message
// brings and removes itself. A one-time listener without a port may wait for something that never happens.
func isHandshake(function *ast.Node) bool {
	if function == nil || function.Kind != ast.KindFunctionExpression || function.Name() == nil || !ast.IsCallExpression(function.Parent) {
		return false
	}
	name := function.Name().Text()
	listener := function.Parent.AsCallExpression()
	if scriptCalledName(listener) != "addEventListener" || literalText(listener.Arguments.Nodes[0]) != "message" {
		return false
	}
	removes, takesPort := false, false
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		takesPort = takesPort || ast.IsPropertyAccessExpression(node) && node.Name().Text() == "ports"
		if ast.IsCallExpression(node) {
			call := node.AsCallExpression()
			if arguments := call.Arguments.Nodes; scriptCalledName(call) == "removeEventListener" && len(arguments) == 2 &&
				ast.IsIdentifier(arguments[1]) && arguments[1].Text() == name {
				removes = true
			}
		}
		return removes && takesPort || node.ForEachChild(visit)
	}
	return visit(function.Body())
}

// returnsEarly is true when the function that holds the body can return before the position. The filter of a handshake
// does not count: the message it waits for comes.
func returnsEarly(body *ast.Node, position int) bool {
	if ast.IsBlock(body) && isHandshake(body.Parent) {
		return returnsAfterFilter(body, position)
	}
	return returnsBefore(body, position)
}

// returnsAfterFilter is returnsBefore without the first statement, where a handshake turns other messages away.
func returnsAfterFilter(body *ast.Node, position int) bool {
	statements := body.Statements()
	return len(statements) > 1 && slices.ContainsFunc(statements[1:], func(statement *ast.Node) bool {
		return statement.Pos() < position && !ast.IsFunctionLike(statement) &&
			(statement.Kind == ast.KindReturnStatement || returnsBefore(statement, position))
	})
}

// The function of a page script that the native application calls with the state of its Safari extension.
const hostEntry = "show"

// calledOnlyFromOutside is true for a top-level function that the script itself never mentions.
func calledOnlyFromOutside(function *ast.Node, mentions []*ast.Node) bool {
	return ast.IsFunctionDeclaration(function) && ast.IsSourceFile(function.Parent) &&
		!slices.ContainsFunc(mentions, func(mention *ast.Node) bool { return mention != function.Name() })
}
