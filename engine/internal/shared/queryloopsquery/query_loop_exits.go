// Port of lib/performance/query-loops/query-loop-exits.ts.
package queryloopsquery

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func exitsLoop(statement *ast.Node, owner *ast.Node) bool {
	if ast.IsBlock(statement) {
		statements := tsx.Statements(statement)
		return len(statements) == 1 && exitsLoop(statements[0], owner)
	}
	return ast.IsReturnStatement(statement) ||
		ast.IsThrowStatement(statement) ||
		(ast.IsBreakStatement(statement) && collections.BreaksOutOf(statement, owner))
}

func followedByExit(statements []*ast.Node, current *ast.Node, owner model.RepeatOwner) bool {
	for index := indexOfNode(statements, current) + 1; index < len(statements); index++ {
		next := statements[index]
		if exitsLoop(next, owner) {
			return true
		}
		if !ast.IsVariableStatement(next) && !ast.IsExpressionStatement(next) {
			return false
		}
	}
	return false
}

func runsAtMostOnce(call model.QueryCall, owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	if ast.IsFunctionLike(owner) {
		return false
	}
	exits := false
	checkedStatement := false
	for current := call; current != owner; current = parentOf(current) {
		parent := parentOf(current)
		// A catch may retry the failed query; a finally can replace a return with continue.
		if ast.IsTryStatement(parent) || ast.IsFunctionLike(parent) || ast.IsSwitchStatement(parent) {
			return false
		}
		if ast.IsReturnStatement(current) || ast.IsThrowStatement(current) {
			exits = true
		}
		if !checkedStatement && ast.IsBlock(parent) {
			checkedStatement = true
			if !ast.IsVariableStatement(current) && !ast.IsExpressionStatement(current) {
				continue
			}
			if followedByExit(tsx.Statements(parent), current, owner) {
				exits = true
			}
		}
	}
	// An inner break still runs once per outer item. Keep the advisory in ambiguous nested loops.
	return exits && collections.FindRepeatOwner(owner, typeChecker) == nil
}

// `for (let index = 0; index < rows.length; index++)` walks a collection rather than counting
// attempts.
func iteratedByCounter(loop *ast.Node) bool {
	conditionNode := loop.AsForStatement().Condition
	if conditionNode == nil {
		return false
	}
	condition := skipOuterExpressions(conditionNode)
	return ast.IsBinaryExpression(condition) &&
		ast.IsPropertyAccessExpression(condition.AsBinaryExpression().Right) &&
		condition.AsBinaryExpression().Right.Name().Text() == "length"
}

// `for (let attempt = 0; ; attempt++) { try { return await save(row); } catch { ... } }` repeats
// the call only after a failure. A collection loop that leaves on success still runs it once per
// item.
func retriesUntilSuccess(call model.QueryCall, owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	if !ast.IsForStatement(owner) && !ast.IsWhileStatement(owner) && !ast.IsDoStatement(owner) {
		return false
	}
	if ast.IsForStatement(owner) && iteratedByCounter(owner) {
		return false
	}
	exits := false
	retried := false
	for current := call; current != owner; current = parentOf(current) {
		parent := parentOf(current)
		if ast.IsFunctionLike(parent) || ast.IsSwitchStatement(parent) {
			return false
		}
		if ast.IsReturnStatement(current) {
			exits = true
		}
		if ast.IsTryStatement(parent) && parent.AsTryStatement().TryBlock == current && parent.AsTryStatement().CatchClause != nil {
			retried = true
		}
		if !exits && ast.IsBlock(parent) && (ast.IsVariableStatement(current) || ast.IsExpressionStatement(current)) {
			statements := tsx.Statements(parent)
			next := nodeAt(statements, indexOfNode(statements, current)+1)
			if next != nil && exitsLoop(next, owner) {
				exits = true
			}
		}
	}
	// A retry inside an item loop still runs once per outer item.
	return exits && retried && collections.FindRepeatOwner(owner, typeChecker) == nil
}

// `const taken = await find(candidate); if (!taken) return candidate;` in a counter loop probes
// until the first free value, so it normally runs once. A collection loop that exits on a miss
// still runs per item.
func probesUntilFree(call model.QueryCall, owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	if !ast.IsForStatement(owner) && !ast.IsWhileStatement(owner) && !ast.IsDoStatement(owner) {
		return false
	}
	if (ast.IsForStatement(owner) && iteratedByCounter(owner)) || collections.FindRepeatOwner(owner, typeChecker) != nil {
		return false
	}
	expression := sharedmisc.OutermostExpression(call)
	if ast.IsAwaitExpression(parentOf(expression)) {
		expression = sharedmisc.OutermostExpression(parentOf(expression))
	}
	declaration := parentOf(expression)
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	statement := parentOf(parentOf(declaration))
	block := parentOf(statement)
	if !ast.IsVariableStatement(statement) || !ast.IsBlock(block) || parentOf(block) != owner {
		return false
	}
	statements := tsx.Statements(block)
	next := nodeAt(statements, indexOfNode(statements, statement)+1)
	if next == nil || !ast.IsIfStatement(next) || next.AsIfStatement().ElseStatement != nil {
		return false
	}
	condition := skipOuterExpressions(tsx.Unreparse(next.AsIfStatement().Expression))
	thenStatement := next.AsIfStatement().ThenStatement
	exit := thenStatement
	if ast.IsBlock(thenStatement) {
		exit = nodeAt(tsx.Statements(thenStatement), 0)
	}
	return ast.IsPrefixUnaryExpression(condition) &&
		condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken &&
		collections.SameBinding(skipOuterExpressions(condition.AsPrefixUnaryExpression().Operand), declaration.Name(), typeChecker) &&
		exit != nil &&
		ast.IsReturnStatement(exit)
}

// onlyCalledOnFailure of query-loop-exits.ts. TypeScript memoises the answer per method in a WeakMap. The answer is a
// pure function of the syntax tree, so the Go port recomputes it: the findings are the same, a method asked about twice
// walks its scope twice.
func onlyCalledOnFailure(method *ast.Node) bool {
	return findFailureOnlyCallers(method)
}

func findFailureOnlyCallers(method *ast.Node) bool {
	nameNode := method.Name()
	if nameNode == nil || !(ast.IsIdentifier(nameNode) || ast.IsPrivateIdentifier(nameNode)) || nameNode.Text() == "" {
		return false
	}
	name := nameNode.Text()
	isPrivate := ast.IsPrivateIdentifier(nameNode) || ast.GetCombinedModifierFlags(method)&ast.ModifierFlagsPrivate != 0
	var scope *ast.Node
	if ast.IsMethodDeclaration(method) {
		if isPrivate {
			scope = parentOf(method)
		}
	} else if ast.IsFunctionDeclaration(method) && ast.GetCombinedModifierFlags(method)&ast.ModifierFlagsExport == 0 {
		scope = sourceFileOf(method).AsNode()
	}
	if scope == nil {
		return false
	}
	calls := 0
	failureOnly := true
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if !failureOnly {
			return
		}
		if ast.IsCallExpression(node) {
			callee := expressionOf(node)
			var matches bool
			if ast.IsMethodDeclaration(method) {
				matches = ast.IsPropertyAccessExpression(callee) &&
					expressionOf(callee).Kind == ast.KindThisKeyword &&
					callee.Name().Text() == name
			} else {
				matches = ast.IsIdentifier(callee) && callee.Text() == name
			}
			if matches {
				calls++
				if !insideFailureHandler(node, method) {
					failureOnly = false
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return calls > 0 && failureOnly
}

func isFailureCallback(node *ast.Node) bool {
	if !ast.IsArrowFunction(node) && !ast.IsFunctionExpression(node) {
		return false
	}
	call := parentOf(sharedmisc.OutermostExpression(node))
	return ast.IsCallExpression(call) &&
		ast.IsPropertyAccessExpression(expressionOf(call)) &&
		expressionOf(call).Name().Text() == "catch" &&
		astkit.Argument(call, 0) == sharedmisc.OutermostExpression(node)
}

// A catch block, a `.catch()` handler, or code reached only through them, up to `boundary`.
func insideFailureHandler(node *ast.Node, boundary *ast.Node) bool {
	for current := parentOf(node); current != nil && current != boundary; current = parentOf(current) {
		if ast.IsCatchClause(current) || isFailureCallback(current) {
			return true
		}
		if ast.IsFunctionLike(current) && !ast.IsArrowFunction(current) && !ast.IsFunctionExpression(current) {
			return false
		}
	}
	return false
}

// Rollback and cleanup work that runs only after a failure, not once per item of a normal run.
func onFailurePath(call model.QueryCall) bool {
	if insideFailureHandler(call, nil) {
		return true
	}
	method := tsx.FindAncestor(call, func(node *ast.Node) bool {
		return ast.IsFunctionLike(node) && !ast.IsArrowFunction(node) && !ast.IsFunctionExpression(node)
	})
	return method != nil && (ast.IsMethodDeclaration(method) || ast.IsFunctionDeclaration(method)) && onlyCalledOnFailure(method)
}
