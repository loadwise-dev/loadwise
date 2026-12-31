package queryloopsrequest

import (
	"slices"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// How many variables and callbacks a response is followed through.
const maxResponseDepth = 4

// noIndex marks a value that is the response itself, not a list of Promise.all results.
const noIndex = -1

// responseFlow follows one response to the places that could read its body as a stream. A limit on the whole call
// would cut a long download or event stream, so the missing one may be meant.
type responseFlow struct {
	// Whoever calls this function, a framework or project code, may stream the response it returns.
	returner *ast.Node
	context  *rule.Context
}

// passesBodyOn reports `const { body } = await fetch(url)`, `.then((answer) => answer.body)` and the like.
func passesBodyOn(request, returner *ast.Node, context *rule.Context) bool {
	return responseFlow{returner, context}.handsOn(request, noIndex, 0)
}

// handsOn takes a value that is the response, a promise of it, or with index a list holding it at that place.
func (flow responseFlow) handsOn(value *ast.Node, index, depth int) bool {
	if depth > maxResponseDepth {
		return true
	}
	node := sharedmisc.OutermostExpression(value)
	parent := tsx.Parent(node)
	if chained, method := methodCallOn(node); chained != nil && reactionMethod.Test(method) {
		if method != "then" {
			return flow.handsOn(chained, index, depth)
		}
		return flow.callbackHandsOn(chained, index, depth)
	}
	switch parent.Kind {
	case ast.KindAwaitExpression:
		return flow.handsOn(parent, index, depth)
	case ast.KindPropertyAccessExpression:
		return index == noIndex && parent.Name().Text() == "body"
	case ast.KindElementAccessExpression:
		key := sharedmisc.UnwrapExpression(parent.AsElementAccessExpression().ArgumentExpression)
		if index != noIndex {
			return ast.IsNumericLiteral(key) && key.Text() == strconv.Itoa(index) && flow.handsOn(parent, noIndex, depth)
		}
		return ast.IsStringLiteralLike(key) && key.Text() == "body"
	case ast.KindVariableDeclaration:
		return flow.bindingHandsOn(parent.Name(), index, parent.Parent, depth)
	case ast.KindBinaryExpression:
		assignment := parent.AsBinaryExpression()
		left := assignment.Left
		if assignment.OperatorToken.Kind != ast.KindEqualsToken || assignment.Right != node || !ast.IsIdentifier(left) {
			return false
		}
		return flow.usesHandOn(left, index, ast.GetSourceFileOfNode(left).AsNode(), depth)
	case ast.KindArrayLiteralExpression:
		combinator := tsx.Parent(parent)
		if !isPromiseCombinator(combinator) {
			return false
		}
		return flow.handsOn(combinator, slices.Index(parent.Elements(), node), depth)
	case ast.KindNewExpression:
		// `new Response(answer)` streams what it is given.
		constructor := parent.Expression()
		return index == noIndex && ast.IsIdentifier(constructor) && constructor.Text() == "Response"
	case ast.KindReturnStatement, ast.KindArrowFunction:
		return flow.returner != nil && coresyntaxast.EnclosingFunction(node) == flow.returner
	}
	return false
}

func (flow responseFlow) callbackHandsOn(then *ast.Node, index, depth int) bool {
	arguments := tsx.Arguments(then)
	if len(arguments) == 0 {
		return flow.handsOn(then, index, depth)
	}
	callback := sharedmisc.UnwrapExpression(arguments[0])
	if !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
		return false
	}
	parameters := tsx.Parameters(callback)
	if len(parameters) == 0 {
		return false
	}
	name := parameters[0].Name()
	if flow.bindingHandsOn(name, index, callback, depth) {
		return true
	}
	// `.then((answer) => { check(answer); return answer })` leaves the response to whoever waits for the chain.
	return ast.IsIdentifier(name) && returnsName(callback, name.Text()) && flow.handsOn(then, index, depth+1)
}

func returnsName(function *ast.Node, name string) bool {
	named := func(value *ast.Node) bool {
		value = sharedmisc.UnwrapExpression(value)
		return ast.IsIdentifier(value) && value.Text() == name
	}
	body := function.Body()
	if !ast.IsBlock(body) {
		return named(body)
	}
	var returns func(*ast.Node) bool
	returns = func(node *ast.Node) bool {
		if ast.IsReturnStatement(node) {
			return node.Expression() != nil && named(node.Expression())
		}
		return !ast.IsFunctionLike(node) && tsx.ForEachChildUntil(node, returns)
	}
	return returns(body)
}

// bindingHandsOn reads the name, or pattern, that receives the value.
func (flow responseFlow) bindingHandsOn(name *ast.Node, index int, scope *ast.Node, depth int) bool {
	switch {
	case ast.IsIdentifier(name):
		for scope.Parent != nil && !ast.IsFunctionLike(scope) {
			scope = scope.Parent
		}
		return flow.usesHandOn(name, index, scope, depth)
	case ast.IsObjectBindingPattern(name):
		return index == noIndex && slices.ContainsFunc(name.Elements(), func(element *ast.Node) bool {
			property := element.PropertyName()
			if property == nil {
				property = element.Name()
			}
			return element.AsBindingElement().DotDotDotToken != nil || ast.IsIdentifier(property) && property.Text() == "body"
		})
	case ast.IsArrayBindingPattern(name) && index != noIndex:
		elements := name.Elements()
		return index < len(elements) && elements[index].Name() != nil &&
			flow.bindingHandsOn(elements[index].Name(), noIndex, scope, depth)
	}
	return false
}

func (flow responseFlow) usesHandOn(name *ast.Node, index int, scope *ast.Node, depth int) bool {
	return slices.ContainsFunc(coresyntaxast.ReferencesOf(name, scope, flow.context.Checker), func(use *ast.Node) bool {
		return use != name && flow.handsOn(use, index, depth+1)
	})
}
