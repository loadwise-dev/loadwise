package quality

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const guardedEntryReason = "This file reports here that its own main function failed, when it is run directly."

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
