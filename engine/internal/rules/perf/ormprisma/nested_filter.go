package ormprisma

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A guard or another statement could limit the work to a single row.
func nestedExistence(call, predicate, length *ast.Node, context *rule.Context) bool {
	comparison := tsx.Parent(sharedmisc.OutermostExpression(length))
	owner := tsx.Parent(sharedmisc.OutermostExpression(comparison))
	local := ast.IsVariableDeclaration(owner)
	if local {
		list := tsx.Parent(owner)
		statement := tsx.Parent(list)
		block := tsx.Parent(statement)
		if !ast.IsVariableDeclarationList(list) || list.Flags&ast.NodeFlagsConst == 0 ||
			list.AsVariableDeclarationList().Declarations.Nodes[0] != owner || !ast.IsVariableStatement(statement) ||
			!ast.IsBlock(block) || tsx.Statements(block)[0] != statement {
			return false
		}
		owner = tsx.Parent(block)
	} else if ast.IsReturnStatement(owner) {
		block := tsx.Parent(owner)
		if !ast.IsBlock(block) || len(tsx.Statements(block)) != 1 {
			return false
		}
		owner = tsx.Parent(block)
	}
	if !ast.IsArrowFunction(owner) || collections.SyncCallback(owner) == nil || !ast.IsArrowFunction(predicate) {
		return false
	}
	outer := tsx.Parent(owner)
	if !ast.IsCallExpression(outer) || ast.IsOptionalChain(outer) || len(tsx.Arguments(outer)) != 1 ||
		!ast.IsPropertyAccessExpression(outer.Expression()) {
		return false
	}
	if outer.Expression().Name().Text() == "map" {
		return mappedLookup(call, predicate, owner, outer, context)
	}
	children := call.Expression().Expression()
	records := outer.Expression().Expression()
	return !local && outer.Expression().Name().Text() == "some" && directCallbackField(children, owner) && literalFieldTest(predicate, context) &&
		dynamicFilterArray(children, context) && filterInputRoot(records, context) && dynamicFilterArray(records, context) &&
		collections.IsStandardArrayCall(outer, context.Checker)
}

// A type annotation on a container can hide a fixed list in its initializer,
// even when the last property in the chain is declared as an ordinary array.
func filterInputRoot(records *ast.Node, context *rule.Context) bool {
	if !ast.IsPropertyAccessExpression(records) {
		return ast.IsIdentifier(records)
	}
	root := records.Expression()
	for ast.IsPropertyAccessExpression(root) {
		field := filterField(root, context)
		if field == nil || (ast.IsPropertyDeclaration(field) && field.Initializer() != nil) {
			return false
		}
		root = root.Expression()
	}
	return root.Kind == ast.KindThisKeyword
}

func literalFieldTest(predicate *ast.Node, context *rule.Context) bool {
	test := ast.SkipOuterExpressions(predicate.Body(), ast.OEKAll)
	if !ast.IsBinaryExpression(test) {
		return false
	}
	binary := test.AsBinaryExpression()
	return binary.OperatorToken.Kind == ast.KindEqualsEqualsEqualsToken &&
		(ast.IsStringLiteralLike(binary.Right) || ast.IsNumericLiteral(binary.Right)) &&
		directCallbackField(binary.Left, predicate) && filterField(binary.Left, context) != nil
}

func directCallbackField(field, callback *ast.Node) bool {
	parameters := tsx.Parameters(callback)
	return len(parameters) == 1 && ast.IsIdentifier(parameters[0].Name()) && parameters[0].Initializer() == nil &&
		parameters[0].AsParameterDeclaration().DotDotDotToken == nil && ast.IsPropertyAccessExpression(field) &&
		ast.IsIdentifier(field.Expression()) && field.Expression().Text() == parameters[0].Name().Text()
}

func filterField(field *ast.Node, context *rule.Context) *ast.Node {
	symbol := context.Checker.GetSymbolAtLocation(field.Name())
	if symbol == nil || len(symbol.Declarations) != 1 {
		return nil
	}
	declaration := symbol.Declarations[0]
	if !ast.IsPropertyDeclaration(declaration) && declaration.Kind != ast.KindPropertySignature {
		return nil
	}
	return declaration
}

// Accept caller inputs and collection fields, including empty instance arrays
// populated after construction. Keep tuples and prefilled literals contextual.
func dynamicFilterArray(array *ast.Node, context *rule.Context) bool {
	if !collections.IsArrayType(context.Checker.GetTypeAtLocation(array), context.Checker) {
		return false
	}
	if ast.IsIdentifier(array) {
		symbol := context.Checker.GetSymbolAtLocation(array)
		// Even for an exported function, exclusively bounded callers are
		// enough reason to keep the potential cost contextual.
		return symbol != nil && symbol.ValueDeclaration != nil && ast.IsParameterDeclaration(symbol.ValueDeclaration) &&
			symbol.ValueDeclaration.Initializer() == nil &&
			!collections.MayChange(symbol, symbol.ValueDeclaration.Parent, context.Checker) &&
			knownParameterInputs(symbol.ValueDeclaration, newTrace(context), nil).Size != collectionanalysis.CollectionSizeBounded
	}
	if !ast.IsPropertyAccessExpression(array) {
		return false
	}
	field := filterField(array, context)
	if field == nil {
		return false
	}
	if field.Kind == ast.KindPropertySignature {
		return true
	}
	value := field.Initializer()
	return value == nil || (ast.IsArrayLiteralExpression(value) && len(value.AsArrayLiteralExpression().Elements.Nodes) == 0)
}
