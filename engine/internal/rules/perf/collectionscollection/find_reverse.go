package collectionscollection

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A projection stores references from a second input. Filtering that input
// against the stored references visits every row, including every miss.
func searchesMappedReferences(call *ast.Node, context *rule.Context) bool {
	test := call.Parent
	if !ast.IsPrefixUnaryExpression(test) || test.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken ||
		call.Expression().Name().Text() != "find" {
		return false
	}
	owner := tsx.FindAncestor(test, ast.IsFunctionLike)
	if owner == nil || !ast.IsArrowFunction(owner) || lookupReturn(owner) != test {
		return false
	}
	filter := owner.Parent
	predicate := partitionCallback(call, "find")
	if predicate == nil || partitionCallback(filter, "filter") != owner ||
		tsx.Parameters(owner)[0].Initializer() != nil || tsx.Parameters(predicate)[0].Initializer() != nil {
		return false
	}
	typeChecker := context.Checker
	rows, results := filter.Expression().Expression(), call.Expression().Expression()
	sides := findKeySides(call)
	if sides == nil || !ast.IsIdentifier(sides.Probe) || keyBinding(context, sides.Probe) != tsx.Parameters(owner)[0] ||
		!ast.IsIdentifier(results) || !ast.IsIdentifier(rows) || typeChecker.GetTypeAtLocation(sides.Probe).Flags()&checker.TypeFlagsObject == 0 {
		return false
	}
	field := partitionField(sides.Item, predicate, typeChecker)
	mapping := sharedmisc.ConstInitializer(results, typeChecker)
	project := partitionCallback(mapping, "map")
	if field == "" || project == nil || !ast.IsIdentifier(mapping.Expression().Expression()) ||
		!independentLookupInputs(context, mapping.Expression().Expression(), rows) {
		return false
	}
	scope := tsx.FindAncestor(filter, ast.IsFunctionLike)
	if scope == nil || scope.Body() == nil || !ast.IsBlock(scope.Body()) || firstLookupBinding(scope.Body(), mapping) == nil ||
		!stableLookupParameters(mapping.Expression().Expression(), rows, scope, context) ||
		!collections.IsStandardArrayCall(mapping, typeChecker) || !collections.IsStandardArrayCall(filter, typeChecker) ||
		!collections.IsStandardArrayCall(call, typeChecker) {
		return false
	}
	statements := tsx.Statements(scope.Body())
	if len(statements) < 2 || !startsWithReferenceFilter(statements[1], filter) {
		return false
	}
	return storesMatchedReference(project, field, rows, typeChecker)
}

func startsWithReferenceFilter(statement, filter *ast.Node) bool {
	result := filter
	if ast.IsPropertyAccessExpression(filter.Parent) && filter.Parent.Name().Text() == "map" &&
		ast.IsCallExpression(filter.Parent.Parent) && filter.Parent.Parent.Expression() == filter.Parent {
		result = filter.Parent.Parent
	}
	if ast.IsReturnStatement(statement) {
		return statement.Expression() == result
	}
	if !ast.IsVariableStatement(statement) {
		return false
	}
	declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	return len(declarations) == 1 && declarations[0].Initializer() == result
}

func storesMatchedReference(project *ast.Node, field string, rows *ast.Node, typeChecker *checker.Checker) bool {
	object := lookupReturn(project)
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		return false
	}
	var lookup *ast.Node
	for _, property := range object.Properties() {
		if !ast.IsPropertyAssignment(property) || !ast.IsIdentifier(property.Name()) {
			return false
		}
		if property.Name().Text() == field {
			if lookup != nil {
				return false
			}
			lookup = property.Initializer()
		}
	}
	if lookup == nil {
		return false
	}
	if ast.IsBinaryExpression(lookup) {
		fallback := lookup.AsBinaryExpression()
		if fallback.Right.Kind != ast.KindNullKeyword ||
			fallback.OperatorToken.Kind != ast.KindBarBarToken && fallback.OperatorToken.Kind != ast.KindQuestionQuestionToken {
			return false
		}
		lookup = fallback.Left
	}
	match := partitionCallback(lookup, "find")
	if match == nil || !ast.IsIdentifier(lookup.Expression().Expression()) ||
		typeChecker.GetSymbolAtLocation(lookup.Expression().Expression()) != typeChecker.GetSymbolAtLocation(rows) ||
		!collections.IsStandardArrayCall(lookup, typeChecker) {
		return false
	}
	// Require a field comparison between both rows in the expression or first guard.
	comparison := match.Body()
	if ast.IsBlock(comparison) {
		statements := tsx.Statements(comparison)
		if len(statements) == 0 || !ast.IsIfStatement(statements[0]) {
			return false
		}
		comparison = statements[0].Expression()
	}
	if !ast.IsBinaryExpression(comparison) {
		return false
	}
	test := comparison.AsBinaryExpression()
	return (test.OperatorToken.Kind == ast.KindEqualsEqualsEqualsToken || test.OperatorToken.Kind == ast.KindExclamationEqualsEqualsToken) &&
		partitionField(test.Left, match, typeChecker) != "" && partitionField(test.Right, project, typeChecker) != ""
}
