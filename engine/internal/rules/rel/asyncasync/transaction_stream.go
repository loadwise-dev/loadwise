package asyncasync

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Keep the three operations adjacent. An intervening await, rejection
// handler or reassignment can invalidate the connection between them.
func streamReturnedAfterCommit(statement, value *ast.Node, context *rule.Context) bool {
	block := statement.Parent
	if !ast.IsBlock(block) || !ast.IsTryStatement(block.Parent) {
		return false
	}
	attempt := block.Parent.AsTryStatement()
	if block != attempt.TryBlock || attempt.CatchClause == nil || attempt.FinallyBlock != nil {
		return false
	}
	steps := tsx.Statements(block)
	recovery := tsx.Statements(attempt.CatchClause.AsCatchClause().Block)
	if len(steps) < 4 || steps[len(steps)-1] != statement || len(recovery) == 0 {
		return false
	}
	commit, rollback := steps[len(steps)-2], recovery[0]
	var flag *ast.Node
	if ast.IsIfStatement(commit) {
		if !ast.IsIfStatement(rollback) || !ast.IsIdentifier(commit.Expression()) || !ast.IsIdentifier(rollback.Expression()) ||
			commit.AsIfStatement().ElseStatement != nil || rollback.AsIfStatement().ElseStatement != nil {
			return false
		}
		flag = astkit.ValueDeclaration(commit.Expression(), context.Checker)
		if flag == nil || flag != astkit.ValueDeclaration(rollback.Expression(), context.Checker) ||
			!ast.IsVariableDeclaration(flag) || coresyntaxast.IsConstDeclaration(flag) {
			return false
		}
	}
	pending := astkit.ValueDeclaration(value, context.Checker)
	if pending == nil || !ast.IsVariableDeclaration(pending) || !coresyntaxast.IsConstDeclaration(pending) ||
		pending.Parent.Parent != steps[len(steps)-3] || len(pending.Parent.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return false
	}
	stream := pending.Initializer()
	if stream == nil || !ast.IsCallExpression(stream) || len(tsx.Arguments(stream)) == 0 || ast.IsOptionalChain(stream) || !ast.IsPropertyAccessExpression(stream.Expression()) ||
		stream.Expression().Name().Text() != "stream" || !ast.IsIdentifier(stream.Expression().Expression()) {
		return false
	}
	runner := astkit.ValueDeclaration(stream.Expression().Expression(), context.Checker)
	if runner == nil || !ast.IsVariableDeclaration(runner) || !coresyntaxast.IsConstDeclaration(runner) {
		return false
	}
	signature := context.Checker.GetResolvedSignature(stream)
	if signature == nil || signature.Declaration() == nil || !ast.IsMethodSignatureDeclaration(signature.Declaration()) {
		return false
	}
	if !queryRunnerStreamSignature(signature.Declaration()) || !startsTransaction(steps[0], runner, flag, context) {
		return false
	}
	for _, step := range steps[1 : len(steps)-3] {
		if stepExitsBeforeStream(step, steps[0], block, flag, context) {
			return false
		}
	}
	// Another transaction operation, even through a local callback, can
	// disconnect this stream from the transaction started above.
	identifiers := sharedmisc.ScopeIdentifiers(context.Checker, block)
	uses, _ := identifiers.Get(stream.Expression().Expression().Text())
	for _, use := range uses {
		if use.Pos() < steps[0].End() || use.Pos() >= commit.Pos() {
			continue
		}
		receiver := sharedmisc.OutermostExpression(use)
		access := tsx.Parent(receiver)
		switch name, _ := coresyntaxast.StaticMemberName(access); name {
		case "startTransaction", "commitTransaction", "rollbackTransaction":
			if tsx.Unreparse(access.Expression()) == receiver && astkit.ValueDeclaration(use, context.Checker) == runner {
				if name == "rollbackTransaction" && exitsAfterRollback(access, block, runner, context) {
					continue
				}
				return false
			}
		}
	}
	if flag != nil {
		// Any other use of the guard between start and commit could reset it,
		// including an assignment inside a callback passed to stream.
		references, _ := identifiers.Get(commit.Expression().Text())
		for _, reference := range references {
			if reference.Pos() >= steps[0].End() && reference.Pos() < commit.Pos() && astkit.ValueDeclaration(reference, context.Checker) == flag {
				return false
			}
		}
		commit, rollback = commit.AsIfStatement().ThenStatement, rollback.AsIfStatement().ThenStatement
	}
	return awaitsTransactionStep(commit, runner, "commitTransaction", context) &&
		awaitsTransactionStep(rollback, runner, "rollbackTransaction", context)
}

// A direct rollback on a terminating cancellation branch cannot close
// the transaction on the path that reaches the stream.
func exitsAfterRollback(access, block, runner *ast.Node, context *rule.Context) bool {
	statement := tsx.FindAncestor(access, ast.IsExpressionStatement)
	if statement == nil || !ast.IsBlock(statement.Parent) || !awaitsTransactionStep(statement, runner, "rollbackTransaction", context) ||
		statement.Expression().Expression() != access.Parent {
		return false
	}
	branch := statement.Parent
	guard := branch.Parent
	if !ast.IsIfStatement(guard) || guard.Parent != block || guard.AsIfStatement().ThenStatement != branch || !alwaysLeaves(branch) {
		return false
	}
	condition := sharedmisc.UnwrapExpression(guard.Expression())
	if !ast.IsIdentifier(condition) {
		return false
	}
	parameter := astkit.ValueDeclaration(condition, context.Checker)
	if parameter == nil || !ast.IsParameterDeclaration(parameter) ||
		collections.MayChange(context.Checker.GetSymbolAtLocation(condition), block, context.Checker) {
		return false
	}
	start := tsx.Statements(block)[0]
	return !ast.IsIfStatement(start) || len(coresyntaxast.ReferencesOf(parameter.Name(), start.Expression(), context.Checker)) == 0
}

func queryRunnerStreamSignature(method *ast.Node) bool {
	owner := method.Parent
	if !ast.IsInterfaceDeclaration(owner) || owner.Name().Text() != "QueryRunner" {
		return false
	}
	parameters := tsx.Parameters(method)
	result := tsx.DeclaredType(method)
	if len(parameters) == 0 || tsx.DeclaredType(parameters[0]) == nil || tsx.DeclaredType(parameters[0]).Kind != ast.KindStringKeyword ||
		result == nil || !ast.IsTypeReferenceNode(result) || !ast.IsIdentifier(result.AsTypeReferenceNode().TypeName) ||
		result.AsTypeReferenceNode().TypeName.Text() != "Promise" || len(result.TypeArguments()) != 1 {
		return false
	}
	stream := result.TypeArguments()[0]
	if !ast.IsTypeReferenceNode(stream) || !ast.IsIdentifier(stream.AsTypeReferenceNode().TypeName) {
		return false
	}
	name := stream.AsTypeReferenceNode().TypeName.Text()
	return name == "ReadStream" || name == "Readable"
}

func startsTransaction(step, runner, flag *ast.Node, context *rule.Context) bool {
	if flag == nil {
		return awaitsTransactionStep(step, runner, "startTransaction", context)
	}
	if !ast.IsIfStatement(step) || !ast.IsBlock(step.AsIfStatement().ThenStatement) || step.AsIfStatement().ElseStatement != nil {
		return false
	}
	if disabledTransactionGuard(step.Expression(), context) {
		return false
	}
	body := tsx.Statements(step.AsIfStatement().ThenStatement)
	if len(body) != 2 || !awaitsTransactionStep(body[0], runner, "startTransaction", context) ||
		!ast.IsExpressionStatement(body[1]) || !ast.IsBinaryExpression(body[1].Expression()) {
		return false
	}
	assignment := body[1].Expression().AsBinaryExpression()
	return assignment.OperatorToken.Kind == ast.KindEqualsToken && assignment.Right.Kind == ast.KindTrueKeyword &&
		ast.IsIdentifier(assignment.Left) && astkit.ValueDeclaration(assignment.Left, context.Checker) == flag
}

func disabledTransactionGuard(expression *ast.Node, context *rule.Context) bool {
	condition := sharedmisc.UnwrapExpression(expression)
	if ast.IsBinaryExpression(condition) && condition.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken {
		guard := condition.AsBinaryExpression()
		return disabledTransactionGuard(guard.Left, context) || disabledTransactionGuard(guard.Right, context)
	}
	return coresyntaxast.StaticFalsy(condition, context.Checker) ||
		(ast.IsPrefixUnaryExpression(condition) && condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken &&
			coresyntaxast.StaticTruthy(condition.AsPrefixUnaryExpression().Operand, context.Checker))
}

func awaitsTransactionStep(step, runner *ast.Node, method string, context *rule.Context) bool {
	if ast.IsBlock(step) && len(tsx.Statements(step)) == 1 {
		step = tsx.Statements(step)[0]
	}
	if method == "rollbackTransaction" && ast.IsTryStatement(step) && len(tsx.Statements(step.AsTryStatement().TryBlock)) == 1 {
		step = tsx.Statements(step.AsTryStatement().TryBlock)[0]
	}
	if !ast.IsExpressionStatement(step) || !ast.IsAwaitExpression(step.Expression()) {
		return false
	}
	call := step.Expression().Expression()
	if !ast.IsCallExpression(call) || ast.IsOptionalChain(call) || !ast.IsPropertyAccessExpression(call.Expression()) {
		return false
	}
	receiver := call.Expression().Expression()
	return call.Expression().Name().Text() == method && ast.IsIdentifier(receiver) && astkit.ValueDeclaration(receiver, context.Checker) == runner
}

func stepExitsBeforeStream(step, startStep, block, flag *ast.Node, context *rule.Context) bool {
	if alwaysLeaves(step) || (ast.IsTryStatement(step) && step.AsTryStatement().FinallyBlock != nil && alwaysLeaves(step.AsTryStatement().FinallyBlock)) {
		return true
	}
	if !ast.IsIfStatement(step) || !alwaysLeaves(step.AsIfStatement().ThenStatement) {
		return false
	}
	condition := sharedmisc.UnwrapExpression(step.Expression())
	if coresyntaxast.StaticTruthy(condition, context.Checker) {
		return true
	}
	// Only the inactive path reaches the stream when the start guard
	// is tested again and every active path exits.
	if flag == nil || !ast.IsIdentifier(condition) {
		return false
	}
	start := sharedmisc.UnwrapExpression(startStep.Expression())
	symbol := context.Checker.GetSymbolAtLocation(condition)
	return ast.IsIdentifier(start) && symbol != nil && symbol == context.Checker.GetSymbolAtLocation(start) &&
		!collections.MayChange(symbol, block, context.Checker)
}
