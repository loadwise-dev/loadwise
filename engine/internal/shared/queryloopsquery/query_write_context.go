// Port of lib/performance/query-loops/query-write-context.ts.
package queryloopsquery

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func usesIdentifier(node *ast.Node, uses func(identifier *ast.Node) bool) bool {
	if ast.IsFunctionLike(node) || ast.IsTypeNode(node) {
		return false
	}
	if ast.IsIdentifier(node) {
		return uses(node)
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return usesIdentifier(child, uses) })
}

// rootIdentifier returns nil where TypeScript returns undefined.
func rootIdentifier(expression *ast.Node) *ast.Node {
	value := skipOuterExpressions(expression)
	if ast.IsIdentifier(value) {
		return value
	}
	if ast.IsPropertyAccessExpression(value) || ast.IsElementAccessExpression(value) {
		return rootIdentifier(expressionOf(value))
	}
	return nil
}

func isWriteTarget(node *ast.Node) bool {
	parent := parentOf(node)
	if ast.IsBinaryExpression(parent) {
		binary := parent.AsBinaryExpression()
		return binary.Left == node &&
			binary.OperatorToken.Kind >= ast.KindFirstAssignment &&
			binary.OperatorToken.Kind <= ast.KindLastAssignment
	}
	if ast.IsPrefixUnaryExpression(parent) {
		operator := parent.AsPrefixUnaryExpression().Operator
		return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
	}
	if ast.IsPostfixUnaryExpression(parent) {
		operator := parent.AsPostfixUnaryExpression().Operator
		return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
	}
	return ast.IsDeleteExpression(parent)
}

// A property write can replace what a later use reads, so the binding no longer carries the earlier result.
func hasPropertyWrite(block *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if (ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node)) && isWriteTarget(node) {
			root := rootIdentifier(node)
			if root != nil && typeChecker.GetSymbolAtLocation(root) == symbol {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(block)
}

// awaitedCall returns nil where TypeScript returns undefined.
func awaitedCall(expression *ast.Node) *ast.Node {
	if expression == nil {
		return nil
	}
	value := skipOuterExpressions(expression)
	if !ast.IsAwaitExpression(value) {
		return nil
	}
	call := skipOuterExpressions(expressionOf(value))
	if ast.IsCallExpression(call) {
		return call
	}
	return nil
}

func usesEarlierResult(call *ast.Node, statement *ast.Node, block *ast.Node, typeChecker *checker.Checker) bool {
	for _, argument := range astkit.Arguments(call) {
		used := usesIdentifier(argument, func(identifier *ast.Node) bool {
			var binding *ast.Node
			if symbol := typeChecker.GetSymbolAtLocation(identifier); symbol != nil {
				binding = symbol.ValueDeclaration
			}
			if binding == nil || !ast.IsVariableDeclaration(binding) || !hasNodeFlag(parentOf(binding), ast.NodeFlagsConst) {
				return false
			}
			declaration := parentOf(parentOf(binding))
			if parentOf(declaration) != block || declaration.End() > statement.Pos() || awaitedCall(binding.Initializer()) == nil {
				return false
			}
			symbol := typeChecker.GetSymbolAtLocation(identifier)
			return symbol == nil || !hasPropertyWrite(block, symbol, typeChecker)
		})
		if used {
			return true
		}
	}
	return false
}

func usesReturnedRow(name *ast.Node, block *ast.Node, statements []*ast.Node, typeChecker *checker.Checker) bool {
	returned := typeChecker.GetSymbolAtLocation(name)
	if returned == nil || hasPropertyWrite(block, returned, typeChecker) {
		return false
	}
	for _, statement := range statements {
		var consumer *ast.Node
		if ast.IsExpressionStatement(statement) {
			consumer = awaitedCall(statement.AsExpressionStatement().Expression)
		} else if ast.IsVariableStatement(statement) {
			declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
			if len(declarations) == 1 {
				consumer = awaitedCall(declarations[0].Initializer())
			}
		}
		if consumer == nil {
			continue
		}
		for _, argument := range astkit.Arguments(consumer) {
			if usesIdentifier(argument, func(identifier *ast.Node) bool { return typeChecker.GetSymbolAtLocation(identifier) == returned }) {
				return true
			}
		}
	}
	return false
}

// AwaitedWriteConstraint is awaitedWriteConstraint of query-write-context.ts. The second result is false where
// TypeScript returns undefined.
func AwaitedWriteConstraint(call *ast.Node, typeChecker *checker.Checker) (string, bool) {
	expression := sharedmisc.OutermostExpression(call)
	if !ast.IsAwaitExpression(parentOf(expression)) {
		return "", false
	}
	parent := parentOf(sharedmisc.OutermostExpression(parentOf(expression)))
	statement := parent
	if ast.IsVariableDeclaration(parent) {
		statement = parentOf(parentOf(parent))
	}
	if !ast.IsStatement(statement) || !ast.IsBlock(parentOf(statement)) {
		return "", false
	}
	block := parentOf(statement)
	if usesEarlierResult(call, statement, block, typeChecker) {
		return "This write uses the result of an earlier awaited operation for the same item. Preserve that dependency and each item’s failure handling when reviewing batching.", true
	}
	if !ast.IsVariableDeclaration(parent) || !hasNodeFlag(parentOf(parent), ast.NodeFlagsConst) || !ast.IsIdentifier(parent.Name()) {
		return "", false
	}
	blockStatements := tsx.Statements(block)
	if usesReturnedRow(parent.Name(), block, blockStatements[indexOfNode(blockStatements, statement)+1:], typeChecker) {
		return "A later awaited operation needs the returned row for that item. Preserve each item’s returned values and side-effect ordering when reviewing batching.", true
	}
	return "", false
}
