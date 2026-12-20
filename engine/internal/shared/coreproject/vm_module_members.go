// Port of lib/security/vm-module-members.ts.
package coreproject

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// HasVmMemberReplacement is hasVmMemberReplacement.
func HasVmMemberReplacement(call *ast.Node, receiver *ast.Node, member string, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(receiver) {
		return false
	}
	receiverSymbol := typeChecker.GetSymbolAtLocation(receiver)
	declaration := firstDeclaration(receiverSymbol)
	seen := map[*ast.Node]bool{}
	for declaration != nil && ast.IsVariableDeclaration(declaration) && declaration.Initializer() != nil {
		if seen[declaration] {
			return false
		}
		seen[declaration] = true
		source := sharedmisc.UnwrapExpression(declaration.Initializer())
		if !ast.IsIdentifier(source) {
			break
		}
		declaration = firstDeclaration(typeChecker.GetSymbolAtLocation(source))
	}
	if declaration == nil {
		return false
	}
	// A namespace import exposes named exports. A default import or require exposes the mutable object.
	mutableModule := ast.IsImportClause(declaration) ||
		ast.IsImportEqualsDeclaration(declaration) ||
		(ast.IsVariableDeclaration(declaration) &&
			declaration.Initializer() != nil &&
			coresyntaxast.ResolveRequiredModule(sharedmisc.UnwrapExpression(declaration.Initializer()), typeChecker) != nil)
	if !mutableModule {
		return false
	}

	// Adjacent statements in the same block cannot hide a deferred invocation or intervening write.
	statement := tsx.FindAncestor(call, ast.IsStatement)
	if statement == nil || (!ast.IsExpressionStatement(statement) && !ast.IsReturnStatement(statement)) {
		return false
	}
	if sharedmisc.UnwrapExpression(statement.Expression()) != call {
		return false
	}
	block := tsx.Parent(statement)
	if !ast.IsBlock(block) && !ast.IsSourceFile(block) {
		return false
	}
	statements := tsx.Statements(block)
	statementIndex := slices.Index(statements, statement)
	if statementIndex < 1 {
		return false
	}
	previous := statements[statementIndex-1]
	if !ast.IsExpressionStatement(previous) {
		return false
	}
	assignment := sharedmisc.UnwrapExpression(previous.Expression())
	if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	target := sharedmisc.UnwrapExpression(assignment.AsBinaryExpression().Left)
	if !ast.IsPropertyAccessExpression(target) && !ast.IsElementAccessExpression(target) {
		return false
	}
	owner := sharedmisc.UnwrapExpression(target.Expression())
	if !ast.IsIdentifier(owner) {
		return false
	}
	if name, known := coresyntaxast.StaticMemberName(target); !known || name != member {
		return false
	}
	if typeChecker.GetSymbolAtLocation(owner) != receiverSymbol {
		return false
	}
	replacement := sharedmisc.UnwrapExpression(assignment.AsBinaryExpression().Right)
	return ast.IsArrowFunction(replacement) || ast.IsFunctionExpression(replacement)
}
