// Port of lib/performance/request/request-owned-streams.ts.
package requestframework

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Membership sets, never written after initialisation.
var readStreamLocalMethods = map[string]bool{"on": true, "addListener": true, "once": true, "destroy": true, "pipe": true}
var teardownEvents = map[string]bool{"close": true, "aborted": true}
var teardownSubscribeMethods = map[string]bool{"on": true, "once": true, "addListener": true}

func directMemberCall(node *ast.Node) *ast.Node {
	if node == nil || !ast.IsExpressionStatement(node) {
		return nil
	}
	expression := tsx.Unreparse(node.Expression())
	if ast.IsCallExpression(expression) {
		return expression
	}
	return nil
}

func destroyCallbackTarget(callback *ast.Node) *ast.Node {
	if !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
		return nil
	}
	body := callback.Body()
	var destroy *ast.Node
	if ast.IsBlock(body) {
		statements := tsx.Statements(body)
		if len(statements) == 1 {
			destroy = directMemberCall(statements[0])
		}
	} else if ast.IsCallExpression(body) {
		destroy = body
	}
	if destroy == nil ||
		destroy.QuestionDotToken() != nil ||
		len(destroy.Arguments()) > 0 ||
		!ast.IsPropertyAccessExpression(tsx.Unreparse(destroy.Expression())) {
		return nil
	}
	target := tsx.Unreparse(destroy.Expression())
	targetReceiver := tsx.Unreparse(target.Expression())
	if target.QuestionDotToken() == nil && target.Name().Text() == "destroy" && ast.IsIdentifier(targetReceiver) {
		return targetReceiver
	}
	return nil
}

func isDisconnectHelperBody(callee *ast.Node, typeChecker *checker.Checker) bool {
	symbol := requestsql.ValueSymbol(callee, typeChecker)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	var fn *ast.Node
	if declaration != nil && ast.IsFunctionLike(declaration) {
		fn = declaration
	} else if declaration != nil && ast.IsVariableDeclaration(declaration) && declaration.Initializer() != nil {
		fn = sharedmisc.UnwrapExpression(declaration.Initializer())
	}
	if fn == nil || !ast.IsFunctionLike(fn) || fn.Body() == nil || len(tsx.Parameters(fn)) < 2 {
		return false
	}
	body := fn.Body()
	parameters := tsx.Parameters(fn)
	targetParam := parameters[0].Name()
	destroyParam := parameters[1].Name()
	if !ast.IsIdentifier(targetParam) || !ast.IsIdentifier(destroyParam) {
		return false
	}
	targetSymbol := requestsql.ValueSymbol(targetParam, typeChecker)
	destroySymbol := requestsql.ValueSymbol(destroyParam, typeChecker)
	if targetSymbol == nil || destroySymbol == nil {
		return false
	}
	return requestsql.ContainsMatchingNode(body, func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(tsx.Unreparse(node.Expression())) {
			return false
		}
		access := tsx.Unreparse(node.Expression())
		accessReceiver := tsx.Unreparse(access.Expression())
		if !teardownSubscribeMethods[access.Name().Text()] || !ast.IsIdentifier(accessReceiver) {
			return false
		}
		if requestsql.ValueSymbol(accessReceiver, typeChecker) != targetSymbol {
			return false
		}
		arguments := node.Arguments()
		if len(arguments) < 2 {
			return false
		}
		event, callback := arguments[0], arguments[1]
		if !ast.IsStringLiteralLike(event) || !teardownEvents[event.Text()] {
			return false
		}
		return requestsql.ContainsMatchingNode(callback, func(inner *ast.Node) bool {
			return ast.IsCallExpression(inner) &&
				ast.IsIdentifier(tsx.Unreparse(inner.Expression())) &&
				requestsql.ValueSymbol(tsx.Unreparse(inner.Expression()), typeChecker) == destroySymbol
		}, false)
	}, false)
}

// requestHandlerParameter is `handler.parameters[index]`, nil where the TS reads undefined.
func requestHandlerParameter(handler model.RequestHandlerFunction, index int) *ast.Node {
	parameters := tsx.Parameters(handler)
	if index >= len(parameters) {
		return nil
	}
	return parameters[index]
}

func requestTeardownDestination(statement *ast.Node, handler model.RequestHandlerFunction, typeChecker *checker.Checker) *ast.Node {
	var condition *ast.Node
	if ast.IsIfStatement(statement) {
		condition = sharedmisc.UnwrapExpression(statement.AsIfStatement().Expression)
	}
	cleanup := directMemberCall(statement)
	if cleanup == nil && condition != nil && ast.IsCallExpression(condition) {
		cleanup = condition
	}
	if cleanup == nil || cleanup.QuestionDotToken() != nil {
		return nil
	}
	callee := tsx.Unreparse(cleanup.Expression())
	arguments := cleanup.Arguments()
	if ast.IsPropertyAccessExpression(callee) && callee.QuestionDotToken() == nil && callee.Name().Text() == "once" {
		if len(arguments) < 2 {
			return nil
		}
		event, callback := arguments[0], arguments[1]
		calleeReceiver := tsx.Unreparse(callee.Expression())
		if !ast.IsStringLiteralLike(event) || !ast.IsIdentifier(calleeReceiver) {
			return nil
		}
		var owner *ast.Node
		if symbol := requestsql.ValueSymbol(calleeReceiver, typeChecker); symbol != nil {
			owner = symbol.ValueDeclaration
		}
		if owner == nil || (owner != requestHandlerParameter(handler, 0) && owner != requestHandlerParameter(handler, 1)) {
			return nil
		}
		if event.Text() != "close" && (event.Text() != "aborted" || owner != requestHandlerParameter(handler, 0)) {
			return nil
		}
		return destroyCallbackTarget(callback)
	}
	if ast.IsIdentifier(callee) && len(arguments) >= 2 {
		ownerArg, callback := arguments[0], arguments[1]
		if !ast.IsIdentifier(ownerArg) {
			return nil
		}
		var owner *ast.Node
		if symbol := requestsql.ValueSymbol(ownerArg, typeChecker); symbol != nil {
			owner = symbol.ValueDeclaration
		}
		if owner == nil || (owner != requestHandlerParameter(handler, 0) && owner != requestHandlerParameter(handler, 1)) {
			return nil
		}
		if !isDisconnectHelperBody(callee, typeChecker) {
			return nil
		}
		return destroyCallbackTarget(callback)
	}
	return nil
}

func enclosingChainedStatement(call *ast.Node) *ast.Node {
	current := call
	for ast.IsPropertyAccessExpression(tsx.Parent(current)) &&
		tsx.Unreparse(tsx.Parent(current).Expression()) == current &&
		ast.IsCallExpression(tsx.Parent(tsx.Parent(current))) &&
		tsx.Unreparse(tsx.Parent(tsx.Parent(current)).Expression()) == tsx.Parent(current) {
		current = tsx.Parent(tsx.Parent(current))
	}
	return tsx.Parent(current)
}

func IsRequestOwnedReadStream(call *ast.Node, declaration *ast.Node, receiver *ast.Node, handler model.RequestHandlerFunction, typeChecker *checker.Checker) bool {
	body := handler.Body()
	statement := tsx.Parent(tsx.Parent(declaration))
	registrationStatement := enclosingChainedStatement(call)
	if !ast.IsBlock(body) ||
		!ast.IsVariableStatement(statement) ||
		tsx.Parent(statement) != body ||
		!ast.IsExpressionStatement(registrationStatement) ||
		tsx.Parent(registrationStatement) != body {
		return false
	}
	statements := tsx.Statements(body)
	start := indexOfNode(statements, statement)
	registration := indexOfNode(statements, registrationStatement)
	if start < 0 || registration <= start {
		return false
	}
	symbol := requestsql.ValueSymbol(receiver, typeChecker)
	hasTeardown := false
	for _, candidate := range statements[start+1 : registration] {
		target := requestTeardownDestination(candidate, handler, typeChecker)
		if target != nil && requestsql.ValueSymbol(target, typeChecker) == symbol {
			hasTeardown = true
			break
		}
	}
	if !hasTeardown {
		return false
	}
	references, _ := sharedmisc.IdentifiersByName(body).Get(receiver.Text())
	for _, reference := range references {
		if reference == declaration.Name() || requestsql.ValueSymbol(reference, typeChecker) != symbol {
			continue
		}
		member := tsx.Parent(reference)
		if !ast.IsPropertyAccessExpression(member) ||
			tsx.Unreparse(member.Expression()) != reference ||
			!readStreamLocalMethods[member.Name().Text()] {
			return false
		}
		use := tsx.Parent(member)
		if !ast.IsCallExpression(use) || tsx.Unreparse(use.Expression()) != member {
			return false
		}
		terminal := enclosingChainedStatement(use)
		useParent := tsx.Parent(use)
		if !(ast.IsExpressionStatement(terminal) || (ast.IsArrowFunction(useParent) && useParent.Body() == use)) {
			return false
		}
	}
	return true
}

func IsRequestOwnedStreamCall(callee *ast.Node, call *ast.Node, handler model.RequestHandlerFunction, typeChecker *checker.Checker) bool {
	receiver := tsx.Unreparse(callee.Expression())
	if !ast.IsIdentifier(receiver) {
		return false
	}
	var declaration *ast.Node
	if symbol := requestsql.ValueSymbol(receiver, typeChecker); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsVariableStatement(declaration.Parent.Parent) {
		return false
	}
	if declaration.Parent.Flags&ast.NodeFlagsBlockScoped != ast.NodeFlagsConst {
		return false
	}
	var initializer *ast.Node
	if declaration.Initializer() != nil {
		initializer = sharedmisc.UnwrapExpression(declaration.Initializer())
	}
	callInitializer := initializer
	if initializer != nil && ast.IsAwaitExpression(initializer) {
		callInitializer = sharedmisc.UnwrapExpression(initializer.Expression())
	}
	if callInitializer == nil || !ast.IsCallExpression(callInitializer) {
		return false
	}
	return IsRequestOwnedReadStream(call, declaration, receiver, handler, typeChecker)
}
