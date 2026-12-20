// Port of lib/security/request-forgery/guarded-dispatcher.ts.
//
// A `fetch` call whose `dispatcher` option is an undici Agent built with a custom `connect` function.
// The connector decides which addresses the request may reach, redirect hops included. Its body is
// not checked here, so the finding stays visible with a reason.
package requestforgeryupload

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const maxDepth = 4

const GuardedDispatcherReason = "The request goes through an undici dispatcher with a custom connect function. Confirm that it rejects private and loopback addresses on every connection, redirect hops included."

func constValue(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsIdentifier(identifier) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol != nil && coresyntaxast.HasBitFlag(symbol.Flags, ast.SymbolFlagsAlias) {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration != nil &&
		ast.IsVariableDeclaration(declaration) &&
		coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) &&
		declaration.Initializer() != nil {
		return sharedmisc.UnwrapExpression(declaration.Initializer())
	}
	return nil
}

func returnedExpression(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	signature := typeChecker.GetResolvedSignature(call)
	if signature == nil {
		return nil
	}
	declaration := signature.Declaration()
	if declaration == nil || !ast.IsFunctionLike(declaration) || declaration.Body() == nil {
		return nil
	}
	body := declaration.Body()
	if !ast.IsBlock(body) {
		return sharedmisc.UnwrapExpression(body)
	}
	statements := tsx.Statements(body)
	if len(statements) == 1 && ast.IsReturnStatement(statements[0]) && statements[0].Expression() != nil {
		return sharedmisc.UnwrapExpression(statements[0].Expression())
	}
	return nil
}

func optionsOf(argument *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := sharedmisc.UnwrapExpression(argument)
	resolved := value
	if value != nil && ast.IsIdentifier(value) {
		resolved = constValue(value, typeChecker)
	}
	if resolved != nil && ast.IsObjectLiteralExpression(resolved) {
		return resolved
	}
	return nil
}

func isCustomConnectAgent(expression *ast.Node, typeChecker *checker.Checker, depth int) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if depth >= maxDepth {
		return false
	}
	if ast.IsNewExpression(value) {
		callee := sharedmisc.UnwrapExpression(tsx.Unreparse(value.Expression()))
		var binding *model.ModuleBinding
		if ast.IsIdentifier(callee) {
			binding = securitybindings.ImportedFrom(callee, typeChecker)
		}
		var firstArgument *ast.Node
		if arguments := tsx.Arguments(value); len(arguments) > 0 {
			firstArgument = arguments[0]
		}
		options := optionsOf(firstArgument, typeChecker)
		if binding == nil || binding.Module != "undici" || binding.Exported == nil || *binding.Exported != "Agent" || options == nil {
			return false
		}
		connect, unknown := coresyntaxast.EffectiveProperty(options, "connect", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
		return connect != nil && !unknown
	}
	if ast.IsIdentifier(value) {
		initializer := constValue(value, typeChecker)
		return initializer != nil && isCustomConnectAgent(initializer, typeChecker, depth+1)
	}
	if ast.IsCallExpression(value) {
		returned := returnedExpression(value, typeChecker)
		return returned != nil && isCustomConnectAgent(returned, typeChecker, depth+1)
	}
	if ast.IsConditionalExpression(value) {
		// An opt-out branch (`flag ? undefined : agent`) still leaves the guarded branch as the default.
		conditional := value.AsConditionalExpression()
		branches := []*ast.Node{conditional.WhenTrue, conditional.WhenFalse}
		var guarded []*ast.Node
		for _, branch := range branches {
			if isCustomConnectAgent(branch, typeChecker, depth+1) {
				guarded = append(guarded, branch)
			}
		}
		if len(guarded) == 0 {
			return false
		}
		for _, branch := range branches {
			isGuarded := false
			for _, candidate := range guarded {
				if candidate == branch {
					isGuarded = true
				}
			}
			if !isGuarded && !coresyntaxast.StaticNullish(branch, typeChecker) {
				return false
			}
		}
		return true
	}
	return false
}

func UsesGuardedDispatcher(call *ast.Node, context *model.SecurityRuleContext) bool {
	var secondArgument *ast.Node
	if arguments := call.Arguments(); len(arguments) > 1 {
		secondArgument = arguments[1]
	}
	options := optionsOf(secondArgument, context.Checker)
	if options == nil {
		return false
	}
	dispatcher, unknown := coresyntaxast.EffectiveProperty(options, "dispatcher", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if dispatcher == nil || unknown {
		return false
	}
	var value *ast.Node
	if ast.IsPropertyAssignment(dispatcher) {
		value = dispatcher.Initializer()
	} else if ast.IsShorthandPropertyAssignment(dispatcher) {
		value = dispatcher.Name()
	}
	return value != nil && isCustomConnectAgent(value, context.Checker, 0)
}
