package asyncasync

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A thenable return type alone says nothing about whether the work can fail.
// Follow only unhandled standard promise links to a known rejecting operation.
func rejectingOperation(call *ast.Node, context *rule.Context) bool {
	for ast.IsCallExpression(call) {
		callee := skipOuterExpressions(expressionOf(call))
		if ast.IsIdentifier(callee) {
			return coresyntaxast.IsUnshadowedGlobal(callee, "fetch", context.Checker)
		}
		if !ast.IsPropertyAccessExpression(callee) {
			return false
		}
		receiver := skipOuterExpressions(expressionOf(callee))
		switch callee.Name().Text() {
		case "race":
			return coresyntaxast.IsUnshadowedGlobal(receiver, "Promise", context.Checker) &&
				timedRaceMayReject(call, context)
		case "reject":
			return coresyntaxast.IsUnshadowedGlobal(receiver, "Promise", context.Checker)
		case "write", "close":
			symbol := context.Checker.GetSymbolAtLocation(callee.Name())
			if symbol == nil || len(symbol.Declarations) != 1 {
				return false
			}
			declaration := symbol.Declarations[0]
			owner := tsx.Parent(declaration)
			return owner != nil && ast.IsInterfaceDeclaration(owner) && owner.Name() != nil && owner.Name().Text() == "WritableStreamDefaultWriter" &&
				reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(declaration))
		case "then", "finally":
			handler := argumentAt(call, 0)
			if argumentAt(call, 1) != nil || (handler != nil && handler.Kind == ast.KindSpreadElement) ||
				declaredOutsideDefaultLibrary(call, context) {
				return false
			}
			call = receiver
		default:
			return false
		}
	}
	return false
}

func stableFunction(helper *ast.Node, context *rule.Context) bool {
	if helper == nil {
		return false
	}
	if ast.IsFunctionDeclaration(helper) && helper.Name() != nil {
		symbol := context.Checker.GetSymbolAtLocation(helper.Name())
		return symbol != nil && !assignedBindings(ast.GetSourceFileOfNode(helper), context)[symbol]
	}
	parent := tsx.Parent(helper)
	return parent != nil && ast.IsVariableDeclaration(parent) && coresyntaxast.IsImmutableVariable(parent)
}

func discardedRejection(call, helper *ast.Node, context *rule.Context) bool {
	return discardedRejectionForSymbol(call, helper, calleeSymbol(call, context), context)
}

var rootRejections = rule.NewKey[*recoveryMemo]("asyncasync.rootRejections")

// Only a completed root search is independent of recursion depth and active
// ancestors. Leave argument checks and the synchronous throw fallback per call.
func rootMayReject(call, target *ast.Node, context *rule.Context) bool {
	var completed *recoveryMemo
	if len(astkit.Arguments(call)) == 0 && ast.IsFunctionDeclaration(target) && len(tsx.Parameters(target)) == 0 &&
		!hasAsteriskToken(target) && ast.IsIdentifier(skipOuterExpressions(expressionOf(call))) {
		completed = recoveryFacts(context, rootRejections)
		if rejects, known := completed.lookup(target); known {
			return rejects
		}
	}
	rejects := implementationMayReject(call, target, context, newRejectionSearch())
	// The search already required a stable declaration for a positive result.
	if completed != nil && (rejects || stableFunction(target, context)) {
		completed.remember(target, rejects)
	}
	return rejects
}

func discardedRejectionForSymbol(call, helper *ast.Node, symbol *ast.Symbol, context *rule.Context) bool {
	// A decorator that replaces the method may hand the caller nothing to await or catch.
	if replacedByDecorator(symbol, context) {
		return false
	}
	if rejectingOperation(call, context) || ioCall(call, context) {
		return true
	}
	// The helper may be a guarded overload or filtered out by its parameter shape.
	if target := singleImplementation(symbol); target != nil && coresyntaxast.IsAsyncFunction(target) &&
		rootMayReject(call, target, context) {
		return true
	}
	if helper == nil || !coresyntaxast.IsAsyncFunction(helper) {
		return false
	}
	// A direct synchronous guard can throw into the enclosing async function.
	// Stop after one such call and never infer rejection from a nested callback
	// or a try block where recovery or a finally return could mask the failure.
	var escapes func(node *ast.Node, inspectCalls bool, invocation, function *ast.Node) bool
	escapes = func(node *ast.Node, inspectCalls bool, invocation, function *ast.Node) bool {
		switch node.Kind {
		case ast.KindThrowStatement:
			return true
		case ast.KindBlock:
			for _, statement := range tsx.Statements(node) {
				if escapes(statement, inspectCalls, invocation, function) {
					return true
				}
				// A return that only the data selects leaves a later throw reachable.
				if alwaysLeaves(statement) || returnsForCall(statement, invocation, function, context) {
					break
				}
			}
		case ast.KindIfStatement:
			branch := node.AsIfStatement()
			// An alternate overload's rejection cannot escape this invocation.
			if inspectCalls && tsx.Parent(node) == helper.Body() && tsx.Statements(helper.Body())[0] == node &&
				omittedParameter(call, helper, branch.Expression) {
				return branch.ElseStatement != nil && escapes(branch.ElseStatement, true, invocation, function)
			}
			if fixedByCall(branch.Expression, invocation, function, context) {
				return false
			}
			return escapes(branch.ThenStatement, inspectCalls, invocation, function) ||
				(branch.ElseStatement != nil && escapes(branch.ElseStatement, inspectCalls, invocation, function))
		case ast.KindVariableStatement:
			if !inspectCalls {
				return false
			}
			for _, binding := range node.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
				if initial := binding.Initializer(); initial != nil && awaitedRejection(initial, context) {
					return true
				}
			}
		case ast.KindExpressionStatement, ast.KindReturnStatement:
			if !inspectCalls || node.Expression() == nil {
				return false
			}
			value := skipOuterExpressions(expressionOf(node))
			if ast.IsAwaitExpression(value) {
				return awaitedRejection(value, context)
			}
			if ast.IsReturnStatement(node) {
				return rejectingOperation(value, context)
			}
			if ast.IsCallExpression(value) && ast.IsIdentifier(skipOuterExpressions(expressionOf(value))) {
				guard := inspectableHelper(value, context)
				return guard != nil && !coresyntaxast.IsAsyncFunction(guard) && escapes(guard.Body(), false, value, guard) &&
					stableFunction(guard, context)
			}
		}
		return false
	}
	body := helper.Body()
	if !ast.IsBlock(body) {
		value := skipOuterExpressions(body)
		return (awaitedRejection(value, context) || rejectingOperation(value, context)) && stableFunction(helper, context)
	}
	return escapes(body, true, call, helper) && stableFunction(helper, context)
}

func awaitedRejection(value *ast.Node, context *rule.Context) bool {
	value = skipOuterExpressions(value)
	return ast.IsAwaitExpression(value) && rejectingOperation(skipOuterExpressions(expressionOf(value)), context)
}

func containsReturn(node *ast.Node) bool {
	return !ast.IsFunctionLike(node) && (ast.IsReturnStatement(node) || tsx.ForEachChildUntil(node, containsReturn))
}

// skippedForCall reports an early return this call cannot take: an omitted parameter is undefined, so a test of it
// alone is false.
func skippedForCall(statement, call, function *ast.Node) bool {
	if !ast.IsIfStatement(statement) {
		return false
	}
	branch := statement.AsIfStatement()
	return branch.ElseStatement == nil && omittedParameter(call, function, branch.Expression)
}

// returnsForCall reports an early return this call's arguments may select.
func returnsForCall(node, call, function *ast.Node, context *rule.Context) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if (ast.IsIfStatement(node) || ast.IsSwitchStatement(node)) && containsReturn(node) &&
		!skippedForCall(node, call, function) && fixedByCall(expressionOf(node), call, function, context) {
		return true
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return returnsForCall(child, call, function, context) })
}

// alwaysLeaves reports a statement that returns or throws on every path, so nothing after it runs.
func alwaysLeaves(statement *ast.Node) bool {
	switch statement.Kind {
	case ast.KindReturnStatement, ast.KindThrowStatement:
		return true
	case ast.KindBlock:
		return slices.ContainsFunc(tsx.Statements(statement), alwaysLeaves)
	case ast.KindIfStatement:
		branch := statement.AsIfStatement()
		return branch.ElseStatement != nil && alwaysLeaves(branch.ThenStatement) && alwaysLeaves(branch.ElseStatement)
	case ast.KindSwitchStatement:
		return switchAlwaysLeaves(statement)
	}
	return false
}

func switchAlwaysLeaves(statement *ast.Node) bool {
	clauses := statement.AsSwitchStatement().CaseBlock.AsCaseBlock().Clauses.Nodes
	hasDefault, leaves := false, false
	for index := len(clauses) - 1; index >= 0; index-- {
		statements := tsx.Statements(clauses[index])
		if slices.ContainsFunc(statements, containsBreak) {
			return false
		}
		// A case without its own exit falls through into the one below.
		leaves = leaves || slices.ContainsFunc(statements, alwaysLeaves)
		if !leaves {
			return false
		}
		hasDefault = hasDefault || clauses[index].Kind == ast.KindDefaultClause
	}
	return hasDefault
}

func containsBreak(node *ast.Node) bool {
	return !ast.IsFunctionLike(node) && (ast.IsBreakStatement(node) || tsx.ForEachChildUntil(node, containsBreak))
}

// fixedByCall reports a condition that reads a parameter the call leaves out or gives a literal, so this caller may
// never reach the code behind it.
func fixedByCall(condition, call, function *ast.Node, context *rule.Context) bool {
	if ast.IsIdentifier(condition) {
		symbol := context.Checker.GetSymbolAtLocation(condition)
		if symbol == nil || symbol.ValueDeclaration == nil {
			return false
		}
		declaration := symbol.ValueDeclaration
		for ast.IsBindingElement(declaration) || ast.IsObjectBindingPattern(declaration) || ast.IsArrayBindingPattern(declaration) {
			declaration = tsx.Parent(declaration)
		}
		index := slices.Index(tsx.Parameters(function), declaration)
		if index < 0 {
			return false
		}
		arguments := astkit.Arguments(call)
		return index >= len(arguments) || slices.ContainsFunc(arguments, ast.IsSpreadElement) || isLiteralArgument(arguments[index])
	}
	return tsx.ForEachChildUntil(condition, func(child *ast.Node) bool { return fixedByCall(child, call, function, context) })
}

func isLiteralArgument(argument *ast.Node) bool {
	value := skipOuterExpressions(argument)
	switch value.Kind {
	case ast.KindTrueKeyword, ast.KindFalseKeyword, ast.KindNullKeyword,
		ast.KindObjectLiteralExpression, ast.KindArrayLiteralExpression:
		return true
	case ast.KindIdentifier:
		return value.Text() == "undefined"
	}
	return ast.IsLiteralExpression(value)
}
