package coresuspicious

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A callback typed () => Promise<T> may throw synchronously before .then attaches either handler.
func skipsPromiseSettlement(context *rule.Context, statement *ast.Node) bool {
	block, _, finally := tryParts(statement)
	body := tsx.Statements(block)
	if context.Checker == nil || finally != nil || len(body) != 1 || body[0].Kind != ast.KindReturnStatement {
		return false
	}
	call := expressionOf(body[0])
	if call == nil || call.Kind != ast.KindCallExpression || len(tsx.Arguments(call)) != 2 {
		return false
	}
	method := expressionOf(call)
	if method.Kind != ast.KindPropertyAccessExpression || method.Name().Text() != "then" {
		return false
	}
	operation := expressionOf(method)
	if operation.Kind != ast.KindCallExpression || !ast.IsIdentifier(expressionOf(operation)) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(expressionOf(operation))
	if symbol == nil || symbol.ValueDeclaration == nil || symbol.ValueDeclaration.Kind != ast.KindParameter {
		return false
	}
	signature := tsx.DeclaredType(symbol.ValueDeclaration)
	if signature == nil || signature.Kind != ast.KindFunctionType || !isPromiseTypeNode(tsx.DeclaredType(signature)) {
		return false
	}
	executor := settlementExecutor(context, statement)
	if executor == nil || len(tsx.Parameters(executor)) != 2 {
		return false
	}
	for index, parameter := range tsx.Parameters(executor) {
		if !ast.IsIdentifier(parameter.Name()) || parameter.AsParameterDeclaration().DotDotDotToken != nil {
			return false
		}
		// A shorthand property such as work({resolve}) also passes out a settlement handler.
		uses := coresyntaxast.ReferencesOf(parameter.Name(), executor, context.Checker)
		if len(uses) != 1 || uses[0] != tsx.Arguments(call)[index] {
			return false
		}
	}
	return true
}

func soleStatementArrow(statement *ast.Node) *ast.Node {
	block := tsx.Parent(statement)
	if block.Kind != ast.KindBlock || len(tsx.Statements(block)) != 1 || tsx.Parent(block).Kind != ast.KindArrowFunction {
		return nil
	}
	return tsx.Parent(block)
}

// Accept an executor that runs the try once, directly or after a single promise settles.
// A loop or a reusable callback could settle the promise on another invocation.
func settlementExecutor(context *rule.Context, statement *ast.Node) *ast.Node {
	executor := soleStatementArrow(statement)
	if executor == nil {
		return nil
	}
	parent := tsx.Parent(executor)
	if parent.Kind == ast.KindCallExpression {
		access := expressionOf(parent)
		if access.Kind != ast.KindPropertyAccessExpression || len(tsx.Arguments(parent)) != 1 ||
			tsx.Arguments(parent)[0] != executor || (access.Name().Text() != "finally" && access.Name().Text() != "then") ||
			!isPromiseReceiver(expressionOf(access), true) {
			return nil
		}
		container := tsx.Parent(parent)
		if container.Kind == ast.KindBinaryExpression && container.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
			ast.IsIdentifier(container.AsBinaryExpression().Left) && container.AsBinaryExpression().Right == parent {
			container = tsx.Parent(container)
		}
		if container.Kind != ast.KindExpressionStatement {
			return nil
		}
		executor = soleStatementArrow(container)
		if executor == nil {
			return nil
		}
		parent = tsx.Parent(executor)
	}
	if parent.Kind != ast.KindNewExpression || len(tsx.Arguments(parent)) != 1 || tsx.Arguments(parent)[0] != executor ||
		!coresyntaxast.IsUnshadowedGlobal(expressionOf(parent), "Promise", context.Checker) {
		return nil
	}
	return executor
}
