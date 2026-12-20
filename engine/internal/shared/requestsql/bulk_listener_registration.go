// Port of lib/performance/request/bulk-listener-registration.ts.
package requestsql

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// valueDeclarationOf is `valueSymbol(identifier, checker)?.valueDeclaration`.
func valueDeclarationOf(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := ValueSymbol(identifier, typeChecker)
	if symbol == nil {
		return nil
	}
	return symbol.ValueDeclaration
}

// fromBatchInput follows the entries of a caller-supplied collection, including a scalar normalized to a singleton
// list. key and the result of a missing `key` is nil.
func fromBatchInput(value *ast.Node, method *ast.Node, typeChecker *checker.Checker, key *ast.Node, depth int) bool {
	expression := sharedmisc.UnwrapExpression(value)
	if ast.IsIdentifier(expression) {
		declaration := valueDeclarationOf(expression, typeChecker)
		if declaration != nil && ast.IsParameterDeclaration(declaration) {
			return key == nil && tsx.Parent(declaration) == method
		}
		if depth < MAX_SOURCE_DEPTH {
			if source := ConstSource(expression, typeChecker); source != nil {
				return fromBatchInput(source, method, typeChecker, key, depth+1)
			}
		}
		return false
	}
	if ast.IsElementAccessExpression(expression) || ast.IsPropertyAccessExpression(expression) {
		indexedByKey := false
		if ast.IsElementAccessExpression(expression) {
			argument := expression.AsElementAccessExpression().ArgumentExpression
			indexedByKey = ast.IsIdentifier(argument) && valueDeclarationOf(argument, typeChecker) == key
		}
		nextKey := key
		if indexedByKey {
			nextKey = nil
		}
		return fromBatchInput(expression.Expression(), method, typeChecker, nextKey, depth)
	}
	if ast.IsConditionalExpression(expression) {
		conditional := expression.AsConditionalExpression()
		return fromBatchInput(conditional.WhenTrue, method, typeChecker, key, depth) &&
			fromBatchInput(conditional.WhenFalse, method, typeChecker, key, depth)
	}
	return ast.IsArrayLiteralExpression(expression) && len(expression.Elements()) == 1 &&
		fromBatchInput(expression.Elements()[0], method, typeChecker, key, depth)
}

// iterationEntry returns nil when undefined.
func iterationEntry(loop *ast.Node) *ast.Node {
	initializer := loop.Initializer()
	if ast.IsVariableDeclarationList(initializer) && coresyntaxast.HasBitFlag(initializer.Flags, ast.NodeFlagsConst) {
		declarations := initializer.AsVariableDeclarationList().Declarations.Nodes
		if len(declarations) > 0 {
			return declarations[0]
		}
	}
	return nil
}

func returnsRemoval(method *ast.Node, typeChecker *checker.Checker) bool {
	if method.Body() == nil {
		return false
	}
	statements := tsx.Statements(method.Body())
	if len(statements) == 0 {
		return false
	}
	last := statements[len(statements)-1]
	if !ast.IsReturnStatement(last) {
		return false
	}
	disposer := sharedmisc.UnwrapExpression(last.Expression())
	if disposer == nil || !ast.IsArrowFunction(disposer) || len(tsx.Parameters(disposer)) != 0 {
		return false
	}
	body := disposer.Body()
	var statement *ast.Node
	if ast.IsBlock(body) && len(tsx.Statements(body)) == 1 {
		statement = tsx.Statements(body)[0]
	}
	removalSource := body
	if statement != nil && ast.IsExpressionStatement(statement) {
		removalSource = statement.Expression()
	}
	removal := sharedmisc.UnwrapExpression(removalSource)
	if !ast.IsCallExpression(removal) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(removal.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Expression().Kind != ast.KindThisKeyword ||
		callee.Name().Text() != "removeListener" {
		return false
	}
	arguments := tsx.Arguments(removal)
	var event, callback *ast.Node
	if len(arguments) > 0 {
		event = arguments[0]
	}
	if len(arguments) > 1 {
		callback = arguments[1]
	}
	parameters := tsx.Parameters(method)
	refersTo := func(value *ast.Node, index int) bool {
		return index < len(parameters) && value != nil && ast.IsIdentifier(value) &&
			valueDeclarationOf(value, typeChecker) == parameters[index]
	}
	if !refersTo(event, 0) || callback == nil {
		return false
	}
	if refersTo(callback, 1) {
		return true
	}
	if !ast.IsBinaryExpression(callback) {
		return false
	}
	binary := callback.AsBinaryExpression()
	return binary.OperatorToken.Kind == ast.KindBarBarToken && refersTo(binary.Left, 2) && refersTo(binary.Right, 1)
}

// IsBulkListenerRegistration: a bulk registration API deliberately retains each supplied callback. Verify the
// receiver's own singular API returns its removal callback before treating this loop as delegation.
func IsBulkListenerRegistration(call *ast.Node, loop *ast.Node, typeChecker *checker.Checker) bool {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "addListener" ||
		callee.Expression().Kind != ast.KindThisKeyword || !ast.IsForOfStatement(loop) {
		return false
	}
	method := tsx.FindAncestor(call, ast.IsFunctionLike)
	if method == nil || !ast.IsMethodDeclaration(method) || !ast.IsIdentifier(method.Name()) ||
		method.Name().Text() != "addListeners" || !ast.IsClassLike(tsx.Parent(method)) {
		return false
	}
	var registration *ast.Node
	if calleeSymbol := typeChecker.GetSymbolAtLocation(callee.Name()); calleeSymbol != nil {
		registration = calleeSymbol.ValueDeclaration
	}
	if registration == nil || !ast.IsMethodDeclaration(registration) || tsx.Parent(registration) != tsx.Parent(method) {
		return false
	}
	entry := iterationEntry(loop)
	if entry == nil {
		return false
	}
	outer := EnclosingLoop(loop)
	if outer != nil && !ast.IsForOfStatement(outer) {
		return false
	}
	var key *ast.Node
	if outer != nil {
		key = iterationEntry(outer)
	}
	callArguments := tsx.Arguments(call)
	argumentAt := func(index int) *ast.Node {
		if index < len(callArguments) {
			return callArguments[index]
		}
		return nil
	}
	if outer != nil {
		// Object.keys produces a fresh list with one entry per key. A supplied list can repeat a
		// key and register every listener in that group more than once.
		event := sharedmisc.UnwrapExpression(argumentAt(0))
		keySource := sharedmisc.UnwrapExpression(outer.Expression())
		if key == nil || EnclosingLoop(outer) != nil || !ast.IsCallExpression(keySource) ||
			!IsGlobalMethodCall(keySource, "Object", "keys", typeChecker) || event == nil || !ast.IsIdentifier(event) ||
			valueDeclarationOf(event, typeChecker) != key {
			return false
		}
	}
	callback := sharedmisc.UnwrapExpression(argumentAt(1))
	if callback == nil {
		return false
	}
	origin := callback
	if ast.IsPropertyAccessExpression(callback) {
		origin = callback.Expression()
	}
	return ast.IsIdentifier(origin) && valueDeclarationOf(origin, typeChecker) == entry &&
		fromBatchInput(loop.Expression(), method, typeChecker, key, 0) && returnsRemoval(registration, typeChecker)
}
