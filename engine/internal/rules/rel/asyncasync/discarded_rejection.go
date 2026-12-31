package asyncasync

import (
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
	if rejectingOperation(call, context) {
		return true
	}
	if helper == nil || !coresyntaxast.IsAsyncFunction(helper) {
		return false
	}
	// A direct synchronous guard can throw into the enclosing async function.
	// Stop after one such call and never infer rejection from a nested callback
	// or a try block where recovery or a finally return could mask the failure.
	var escapes func(*ast.Node, bool) bool
	escapes = func(node *ast.Node, inspectCalls bool) bool {
		switch node.Kind {
		case ast.KindThrowStatement:
			return true
		case ast.KindBlock:
			for _, statement := range tsx.Statements(node) {
				if escapes(statement, inspectCalls) {
					return true
				}
				if ast.IsReturnStatement(statement) {
					break
				}
			}
		case ast.KindIfStatement:
			branch := node.AsIfStatement()
			// An alternate overload's rejection cannot escape this invocation.
			if inspectCalls && tsx.Parent(node) == helper.Body() && tsx.Statements(helper.Body())[0] == node &&
				omittedParameter(call, helper, branch.Expression) {
				return branch.ElseStatement != nil && escapes(branch.ElseStatement, true)
			}
			return escapes(branch.ThenStatement, inspectCalls) ||
				(branch.ElseStatement != nil && escapes(branch.ElseStatement, inspectCalls))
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
				return guard != nil && !coresyntaxast.IsAsyncFunction(guard) && escapes(guard.Body(), false) && stableFunction(guard, context)
			}
		}
		return false
	}
	body := helper.Body()
	if !ast.IsBlock(body) {
		value := skipOuterExpressions(body)
		return (awaitedRejection(value, context) || rejectingOperation(value, context)) && stableFunction(helper, context)
	}
	return escapes(body, true) && stableFunction(helper, context)
}

func awaitedRejection(value *ast.Node, context *rule.Context) bool {
	value = skipOuterExpressions(value)
	return ast.IsAwaitExpression(value) && rejectingOperation(skipOuterExpressions(expressionOf(value)), context)
}
