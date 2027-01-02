package ormprisma

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Every mapped row scans a separate input, even when the first item matches.
func mappedLookup(call, predicate, owner, outer *ast.Node, context *rule.Context) bool {
	if !ast.IsPropertyAccessExpression(call.Expression()) || len(tsx.Parameters(owner)) != 1 ||
		len(tsx.Parameters(predicate)) != 1 || !ast.IsIdentifier(tsx.Parameters(owner)[0].Name()) ||
		!ast.IsIdentifier(tsx.Parameters(predicate)[0].Name()) || tsx.Parameters(owner)[0].Name().Text() == tsx.Parameters(predicate)[0].Name().Text() {
		return false
	}
	if valid, matched := comparesRowKeys(predicate.Body(), predicate, owner, context); !valid || !matched {
		return false
	}
	items := call.Expression().Expression()
	records := outer.Expression().Expression()
	if !ast.IsIdentifier(items) || !collections.IsStandardArrayCall(outer, context.Checker) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(items)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	input := symbol.ValueDeclaration
	if ast.IsBindingElement(input) && ast.IsObjectBindingPattern(tsx.Parent(input)) && input.Initializer() == nil {
		parameter := tsx.Parent(tsx.Parent(input))
		if !ast.IsParameterDeclaration(parameter) || parameter.Initializer() != nil ||
			!collections.IsArrayType(context.Checker.GetTypeAtLocation(items), context.Checker) ||
			collections.MayChange(symbol, tsx.Parent(parameter), context.Checker) ||
			classifyBinding(input, newTrace(context)).Size == collectionanalysis.CollectionSizeBounded {
			return false
		}
	} else if !dynamicFilterArray(items, context) {
		return false
	}
	if ast.IsCallExpression(records) {
		return ast.IsIdentifier(records.Expression()) && len(tsx.Arguments(records)) == 1 &&
			ast.IsIdentifier(tsx.Arguments(records)[0]) &&
			collections.IsArrayType(context.Checker.GetTypeAtLocation(records), context.Checker) &&
			classify(records, newTrace(context)).Size != collectionanalysis.CollectionSizeBounded
	}
	return filterInputRoot(records, context) && dynamicFilterArray(records, context)
}

// Only strict field comparisons and literal or enum guards are useful evidence.
// A call in another branch could observe the change in iteration count.
func comparesRowKeys(expression, predicate, owner *ast.Node, context *rule.Context) (valid, matched bool) {
	test := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if !ast.IsBinaryExpression(test) {
		return false, false
	}
	binary := test.AsBinaryExpression()
	left, right := binary.Left, binary.Right
	switch binary.OperatorToken.Kind {
	case ast.KindBarBarToken, ast.KindAmpersandAmpersandToken:
		leftValid, leftMatch := comparesRowKeys(left, predicate, owner, context)
		rightValid, rightMatch := comparesRowKeys(right, predicate, owner, context)
		return leftValid && rightValid, leftMatch || rightMatch
	case ast.KindEqualsEqualsEqualsToken:
		if directCallbackField(left, predicate) && directCallbackField(right, owner) ||
			directCallbackField(right, predicate) && directCallbackField(left, owner) {
			return true, true
		}
		if !directCallbackField(left, predicate) && !directCallbackField(left, owner) {
			return false, false
		}
		if ast.IsPropertyAccessExpression(right) && ast.IsIdentifier(right.Expression()) {
			member := context.Checker.GetSymbolAtLocation(right.Name())
			return member != nil && member.ValueDeclaration != nil && ast.IsEnumMember(member.ValueDeclaration), false
		}
		return ast.IsStringLiteralLike(right) || ast.IsNumericLiteral(right), false
	}
	return false, false
}
