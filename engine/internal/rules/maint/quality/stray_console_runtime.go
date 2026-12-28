package quality

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const guardedEntryReason = "This file reports here that its own main function failed, when it is run directly."

// Require a leading return in the same function. A return inside try still runs its finally,
// and a nested function can be called independently.
func returnsInProduction(hoisted hoistedBindingCache, call *ast.Node) bool {
	function := tsx.FindAncestor(call, ast.IsFunctionLike)
	if function == nil || function.Body() == nil || !ast.IsBlock(function.Body()) {
		return false
	}
	statements := function.Body().Statements()
	if len(statements) == 0 || !ast.IsIfStatement(statements[0]) || statements[0].End() > call.Pos() {
		return false
	}
	guard := statements[0].AsIfStatement()
	branch := guard.ThenStatement
	if ast.IsBlock(branch) && len(branch.Statements()) == 1 {
		branch = branch.Statements()[0]
	}
	if !ast.IsReturnStatement(branch) || !ast.IsBinaryExpression(guard.Expression) {
		return false
	}
	condition := guard.Expression.AsBinaryExpression()
	flag := condition.Left
	return condition.OperatorToken.Kind == ast.KindEqualsEqualsEqualsToken &&
		ast.IsStringLiteral(condition.Right) && condition.Right.Text() == "production" &&
		ast.IsPropertyAccessExpression(flag) && flag.Name().Text() == "NODE_ENV" &&
		isProcessMember(flag.Expression(), "env") && !hasLocalBinding(hoisted, flag, "process", nil)
}

// isGuardedEntryCatch is `if (require.main === module) main().catch(report)` at the top of the module that declares main.
func isGuardedEntryCatch(node *ast.Node, sourceFile *ast.SourceFile) bool {
	handler := tsx.FindAncestor(node, ast.IsFunctionLike)
	if handler == nil || !ast.IsCallExpression(tsx.Parent(handler)) {
		return false
	}
	catchCall := tsx.Parent(handler)
	statement := tsx.FindAncestor(catchCall, ast.IsExpressionStatement)
	if statement == nil || unwrapStatementExpression(tsx.Unreparse(statement.Expression())) != catchCall || !catchesOwnFunction(catchCall, sourceFile) {
		return false
	}
	guarded := statement
	if ast.IsBlock(tsx.Parent(guarded)) {
		guarded = tsx.Parent(guarded)
	}
	guard := tsx.Parent(guarded)
	return ast.IsIfStatement(guard) && tsx.Parent(guard) == sourceFile.AsNode() && guard.AsIfStatement().ThenStatement == guarded &&
		asksForMainModule(sourceFile, guard.Expression())
}

// catchesOwnFunction is `main().catch(...)` with a main that this module declares, not a step it imports.
func catchesOwnFunction(catchCall *ast.Node, sourceFile *ast.SourceFile) bool {
	callee := tsx.Unreparse(catchCall.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "catch" {
		return false
	}
	started := tsx.Unreparse(callee.Expression())
	if !ast.IsCallExpression(started) || !ast.IsIdentifier(tsx.Unreparse(started.Expression())) {
		return false
	}
	name := tsx.Unreparse(started.Expression()).Text()
	return slices.ContainsFunc(tsx.Statements(sourceFile.AsNode()), func(statement *ast.Node) bool {
		return !ast.IsImportDeclaration(statement) && statementDeclaresName(statement, name)
	})
}

func asksForMainModule(sourceFile *ast.SourceFile, condition *ast.Node) bool {
	switch strings.Join(strings.Fields(tsx.Text(sourceFile, condition)), "") {
	case "require.main===module", "require.main==module", "module===require.main", "import.meta.main":
		return true
	}
	return false
}
