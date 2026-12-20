// Port of lib/performance/request/fresh-loop-socket.ts.
package requestframework

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// guardOperators is a membership set, never written after initialisation.
var guardOperators = map[string]bool{"&&": true, "||": true, "===": true, "!==": true, "<": true, ">": true, "<=": true, ">=": true}

func hasDeclaredAccessor(property *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(property.Name())
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if ast.IsGetAccessorDeclaration(declaration) || ast.IsSetAccessorDeclaration(declaration) {
			return true
		}
	}
	return false
}

func createsNetSocket(expression *ast.Node, typeChecker *checker.Checker) bool {
	allocation := sharedmisc.UnwrapExpression(expression)
	if !ast.IsCallExpression(allocation) && !ast.IsNewExpression(allocation) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(allocation.Expression()))
	if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "Socket" {
		owner := coresyntaxast.ResolveImportedBinding(sharedmisc.UnwrapExpression(tsx.Unreparse(callee.Expression())), typeChecker, nil)
		return owner != nil && owner.Module == "net" && owner.Exported != nil && (*owner.Exported == "*" || *owner.Exported == "default")
	}
	binding := coresyntaxast.ResolveImportedBinding(callee, typeChecker, nil)
	return binding != nil && binding.Module == "net" && binding.Exported != nil && *binding.Exported == "Socket"
}

func assignsFreshSocket(statement *ast.Node, receiver *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	assignment := sharedmisc.UnwrapExpression(tsx.Unreparse(statement.Expression()))
	if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	binary := assignment.AsBinaryExpression()
	target := sharedmisc.UnwrapExpression(binary.Left)
	if !ast.IsPropertyAccessExpression(target) || target.Name().Text() != receiver.Name().Text() {
		return false
	}
	targetOwner := tsx.Unreparse(target.Expression())
	receiverOwner := tsx.Unreparse(receiver.Expression())
	if !ast.IsIdentifier(targetOwner) || !ast.IsIdentifier(receiverOwner) {
		return false
	}
	owner := requestsql.ValueSymbol(receiverOwner, typeChecker)
	var declaration *ast.Node
	if owner != nil {
		declaration = owner.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	if requestsql.ValueSymbol(targetOwner, typeChecker) != owner || hasDeclaredAccessor(receiver, typeChecker) {
		return false
	}
	initializer := sharedmisc.UnwrapExpression(binary.Right)
	if createsNetSocket(initializer, typeChecker) {
		return true
	}
	if !ast.IsCallExpression(initializer) {
		return false
	}
	factoryName := tsx.Unreparse(initializer.Expression())
	if !ast.IsIdentifier(factoryName) {
		return false
	}
	factorySymbol := requestsql.ValueSymbol(factoryName, typeChecker)
	var factory *ast.Node
	if factorySymbol != nil {
		factory = factorySymbol.ValueDeclaration
	}
	if factory == nil || !ast.IsFunctionDeclaration(factory) || factory.Body() == nil || len(tsx.Statements(factory.Body())) != 1 {
		return false
	}
	result := tsx.Statements(factory.Body())[0]
	if !ast.IsReturnStatement(result) || result.Expression() == nil || !createsNetSocket(result.Expression(), typeChecker) {
		return false
	}
	references, _ := sharedmisc.IdentifiersByName(ast.GetSourceFileOfNode(factory).AsNode()).Get(factoryName.Text())
	for _, reference := range references {
		if ast.IsAssignmentTarget(reference) && requestsql.ValueSymbol(reference, typeChecker) == factorySymbol {
			return false
		}
	}
	return true
}

func simpleGuard(condition *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(condition)
	if ast.IsIdentifier(value) || ast.IsNumericLiteral(value) || value.Kind == ast.KindThisKeyword {
		return true
	}
	if ast.IsPropertyAccessExpression(value) {
		return !hasDeclaredAccessor(value, typeChecker) && simpleGuard(tsx.Unreparse(value.Expression()), typeChecker)
	}
	if !ast.IsBinaryExpression(value) {
		return false
	}
	binary := value.AsBinaryExpression()
	return guardOperators[scanner.TokenToString(binary.OperatorToken.Kind)] &&
		simpleGuard(binary.Left, typeChecker) &&
		simpleGuard(binary.Right, typeChecker)
}

func updatesOtherCounter(statement *ast.Node, receiver *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	update := tsx.Unreparse(statement.Expression())
	if !ast.IsPostfixUnaryExpression(update) {
		return false
	}
	counter := tsx.Unreparse(update.AsPostfixUnaryExpression().Operand)
	if !ast.IsPropertyAccessExpression(counter) ||
		tsx.Unreparse(counter.Expression()).Kind != ast.KindThisKeyword ||
		counter.Name().Text() == receiver.Name().Text() {
		return false
	}
	counterSymbol := typeChecker.GetSymbolAtLocation(counter.Name())
	if counterSymbol == nil || len(counterSymbol.Declarations) == 0 || hasDeclaredAccessor(counter, typeChecker) {
		return false
	}
	for _, member := range collections.TypeParts(typeChecker.GetTypeAtLocation(counter)) {
		if member.Flags()&(checker.TypeFlagsNumberLike|checker.TypeFlagsBigIntLike) == 0 {
			return false
		}
	}
	return true
}

// IsFreshLoopSocket walks only the straight-line path in this iteration. A write in a sibling branch,
// an intervening call, or an allocation outside the innermost loop cannot establish freshness.
func IsFreshLoopSocket(receiver *ast.Node, call *ast.Node, loop *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(receiver) || !ast.IsIdentifier(tsx.Unreparse(receiver.Expression())) {
		return false
	}
	if !ast.IsExpressionStatement(tsx.Parent(call)) {
		return false
	}
	statement := tsx.Parent(call)
	for ast.IsBlock(tsx.Parent(statement)) && tsx.Parent(statement) != loop {
		block := tsx.Parent(statement)
		statements := tsx.Statements(block)
		for index := indexOfNode(statements, statement) - 1; index >= 0; index-- {
			prior := statements[index]
			if updatesOtherCounter(prior, receiver, typeChecker) {
				continue
			}
			return assignsFreshSocket(prior, receiver, typeChecker)
		}
		guard := tsx.Parent(block)
		if !ast.IsIfStatement(guard) || !simpleGuard(guard.AsIfStatement().Expression, typeChecker) {
			return false
		}
		statement = guard
	}
	return false
}

// indexOfNode is `nodes.indexOf(node)`.
func indexOfNode(nodes []*ast.Node, node *ast.Node) int {
	for index, candidate := range nodes {
		if candidate == node {
			return index
		}
	}
	return -1
}
