// Port of lib/performance/query-loops/throw-on-miss-loops.ts.
package queryloopstransaction

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormorm"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Reading a lookup is `has`/`get`; the guard is a miss on one of them.
var lookupMethods = map[string]bool{"has": true, "get": true}
var lookupConstructors = map[string]bool{"Map": true, "Set": true}

// Reads that return many rows; a single-row read (`findOne`) builds a lookup of one entry.
var batchedReadMethods = map[string]bool{
	"find": true, "findBy": true, "findMany": true, "findAll": true, "findByIds": true, "findAndCount": true, "getMany": true,
}

// throwOnMissIsAwaited is isAwaited of throw-on-miss-loops.ts; a nil initializer is undefined.
func throwOnMissIsAwaited(initializer *ast.Node) bool {
	return initializer != nil && ast.IsAwaitExpression(skipOuterExpressions(initializer))
}

func isBatchedRead(initializer *ast.Node) bool {
	if initializer == nil {
		return false
	}
	awaited := skipOuterExpressions(initializer)
	if !ast.IsAwaitExpression(awaited) {
		return false
	}
	call := skipOuterExpressions(expressionOf(awaited))
	return ast.IsCallExpression(call) &&
		ast.IsPropertyAccessExpression(expressionOf(call)) &&
		batchedReadMethods[expressionOf(call).Name().Text()]
}

// awaitedNames are the names of the variables declared in `scope` from an awaited call (or only a batched read): the
// read's result.
func awaitedNames(scope *ast.Node, onlyBatched bool) map[string]bool {
	names := map[string]bool{}
	isRead := throwOnMissIsAwaited
	if onlyBatched {
		isRead = isBatchedRead
	}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) && node != scope {
			return
		}
		if ast.IsVariableDeclaration(node) && ast.IsIdentifier(node.Name()) && isRead(tsx.Unreparse(node.Initializer())) {
			names[node.Name().Text()] = true
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return names
}

// isLookupFromBatchedRead is `new Map(items.map(...))`: a lookup built from the result of an awaited read in the same
// function.
func isLookupFromBatchedRead(lookup *ast.Node, owner *ast.Node) bool {
	scope := coresyntaxast.EnclosingFunction(owner)
	if !ast.IsIdentifier(lookup) || scope == nil {
		return false
	}
	built := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if built || (ast.IsFunctionLike(node) && node != scope) {
			return
		}
		if ast.IsVariableDeclaration(node) && ast.IsIdentifier(node.Name()) && node.Name().Text() == lookup.Text() {
			initializer := tsx.Unreparse(node.Initializer())
			if initializer != nil && ast.IsNewExpression(initializer) &&
				ast.IsIdentifier(expressionOf(initializer)) &&
				lookupConstructors[expressionOf(initializer).Text()] {
				built = ormorm.Mentions(initializer, awaitedNames(scope, true))
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return built
}

func missedLookup(condition *ast.Node) *ast.Node {
	negated := skipOuterExpressions(condition)
	if !ast.IsPrefixUnaryExpression(negated) || negated.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken {
		return nil
	}
	lookup := skipOuterExpressions(negated.AsPrefixUnaryExpression().Operand)
	if !ast.IsCallExpression(lookup) || !ast.IsPropertyAccessExpression(expressionOf(lookup)) {
		return nil
	}
	if lookupMethods[expressionOf(lookup).Name().Text()] {
		return expressionOf(expressionOf(lookup))
	}
	return nil
}

// isGuardedByMiss: the call sits in the branch of `if (!byId.has(id))` taken for ids the batched read did not return.
func isGuardedByMiss(call *ast.Node, owner model.RepeatOwner) bool {
	for node := call; parentOf(node) != nil && node != owner; node = parentOf(node) {
		parent := parentOf(node)
		if ast.IsFunctionLike(parent) {
			return false
		}
		// A catch lets the loop continue past the throw, so every missing id still queries.
		if ast.IsTryStatement(parent) && parent.AsTryStatement().TryBlock == node && parent.AsTryStatement().CatchClause != nil {
			return false
		}
		if !ast.IsIfStatement(parent) || parent.AsIfStatement().ThenStatement != node {
			continue
		}
		lookup := missedLookup(tsx.Unreparse(parent.Expression()))
		if lookup != nil && isLookupFromBatchedRead(lookup, owner) {
			return true
		}
	}
	return false
}

// isMissingValueComparison is `item === null` / `item === undefined` on the awaited result itself, not a property or
// another identifier.
func isMissingValueComparison(left *ast.Node, right *ast.Node, names map[string]bool) bool {
	result := skipOuterExpressions(left)
	missing := skipOuterExpressions(right)
	isMissingValue := missing.Kind == ast.KindNullKeyword || (ast.IsIdentifier(missing) && missing.Text() == "undefined")
	return isMissingValue && ast.IsIdentifier(result) && names[result.Text()]
}

func isMissCheck(condition *ast.Node, names map[string]bool) bool {
	test := skipOuterExpressions(condition)
	if ast.IsPrefixUnaryExpression(test) {
		// `!item` only: `!(item === null)` throws for a found row and returns normally on a miss.
		prefix := test.AsPrefixUnaryExpression()
		operand := skipOuterExpressions(prefix.Operand)
		return prefix.Operator == ast.KindExclamationToken && ast.IsIdentifier(operand) && names[operand.Text()]
	}
	if !ast.IsBinaryExpression(test) {
		return false
	}
	binary := test.AsBinaryExpression()
	return binary.OperatorToken.Kind == ast.KindEqualsEqualsEqualsToken &&
		isMissingValueComparison(tsx.Unreparse(binary.Left), tsx.Unreparse(binary.Right), names)
}

// isThrowingStatement is a throw statement, or a call to a helper whose resolved return type is `never` (it can only
// throw).
func isThrowingStatement(statement *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsThrowStatement(statement) {
		return true
	}
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	call := skipOuterExpressions(expressionOf(statement))
	if !ast.IsCallExpression(call) {
		return false
	}
	// The type of a call to a `never` function is `never`; the adapter-safe form of reading its signature.
	return typeChecker.GetTypeAtLocation(call).Flags()&checker.TypeFlagsNever != 0
}

func throwsDirectly(statement *ast.Node, typeChecker *checker.Checker) bool {
	if isThrowingStatement(statement, typeChecker) {
		return true
	}
	if !ast.IsBlock(statement) {
		return false
	}
	statements := tsx.Statements(statement)
	return len(statements) == 1 && isThrowingStatement(statements[0], typeChecker)
}

// throwsWhenReadMisses: `const item = await repo.findOne(...); if (!item) throw new NotFoundException();`
func throwsWhenReadMisses(declaration model.FunctionWithBody, typeChecker *checker.Checker) bool {
	names := awaitedNames(declaration, false)
	// Only top-level statements: a throw inside another branch may be skipped for a missing row.
	// Other awaited calls may come first: the loop still ends at the first miss, so one iteration pays.
	body := tsx.Unreparse(declaration.Body())
	if body == nil || !ast.IsBlock(body) {
		return false
	}
	for _, statement := range tsx.Statements(body) {
		if !ast.IsIfStatement(statement) {
			continue
		}
		ifStatement := statement.AsIfStatement()
		if ifStatement.ElseStatement == nil &&
			throwsDirectly(ifStatement.ThenStatement, typeChecker) &&
			isMissCheck(tsx.Unreparse(ifStatement.Expression), names) {
			return true
		}
	}
	return false
}

// IsThrowOnMissValidation is isThrowOnMissValidation of throw-on-miss-loops.ts.
//
// A validation loop after a batched read: only ids missing from the result reach the call, and the
// callee throws on that miss, so the first iteration that reaches it ends the loop.
func IsThrowOnMissValidation(call *ast.Node, owner model.RepeatOwner, callee model.FunctionWithBody, typeChecker *checker.Checker) bool {
	// Iteration callbacks (`Promise.all(ids.map(async ...))`) start every item before a rejection stops anything.
	if ast.IsFunctionLike(owner) {
		return false
	}
	return isGuardedByMiss(call, owner) && throwsWhenReadMisses(callee, typeChecker)
}
