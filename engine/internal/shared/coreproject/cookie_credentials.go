// Port of lib/security/cookie-credentials.ts.
package coreproject

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const maximumCallbackAliases = 4

func inlineHandler(expression *ast.Node) *ast.Node {
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsArrowFunction(value) || (ast.IsFunctionExpression(value) && value.AsFunctionExpression().AsteriskToken == nil) {
		return value
	}
	return nil
}

func runtimeParameters(handler *ast.Node) []*ast.Node {
	parameters := tsx.Parameters(handler)
	if len(parameters) == 0 {
		return parameters
	}
	first := parameters[0]
	if ast.IsIdentifier(first.Name()) && first.Name().Text() == "this" {
		return parameters[1:]
	}
	return parameters
}

func firstRuntimeParameter(handler *ast.Node) *ast.Node {
	parameters := runtimeParameters(handler)
	if len(parameters) == 0 {
		return nil
	}
	return parameters[0]
}

func returnedInlineHandler(declaration *ast.Node) *ast.Node {
	if declaration == nil ||
		!(ast.IsFunctionDeclaration(declaration) || ast.IsArrowFunction(declaration) || ast.IsFunctionExpression(declaration)) {
		return nil
	}
	body := declaration.Body()
	if body == nil {
		return nil
	}
	if !ast.IsBlock(body) {
		return inlineHandler(body)
	}
	statements := tsx.Statements(body)
	if len(statements) == 0 {
		return nil
	}
	last := statements[len(statements)-1]
	if ast.IsReturnStatement(last) && last.Expression() != nil {
		return inlineHandler(last.Expression())
	}
	return nil
}

func resolveCallback(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	direct := inlineHandler(expression)
	if direct != nil {
		return direct
	}
	call := sharedmisc.UnwrapExpression(expression)
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 0 {
		return nil
	}
	return returnedInlineHandler(astkit.ResolvedDeclaration(call, typeChecker))
}

// A namespace member is stable only when it names a declaration in the imported module itself.
func namespaceFunctionBinding(value *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	if !ast.IsPropertyAccessExpression(value) || ast.IsOptionalChain(value) {
		return nil
	}
	receiver := sharedmisc.UnwrapExpression(value.Expression())
	if !ast.IsIdentifier(receiver) {
		return nil
	}
	namespace := typeChecker.GetSymbolAtLocation(receiver)
	importBinding := firstDeclaration(namespace)
	if namespace == nil || importBinding == nil || !ast.IsNamespaceImport(importBinding) || importBinding.Parent.IsTypeOnly() {
		return nil
	}
	binding := typeChecker.GetSymbolAtLocation(value.Name())
	if binding == nil || binding.ValueDeclaration == nil {
		return nil
	}
	source := ast.GetSourceFileOfNode(binding.ValueDeclaration).AsNode()
	module := typeChecker.GetAliasedSymbol(namespace)
	if module != nil && slices.Contains(module.Declarations, source) {
		return binding
	}
	return nil
}

func immutableFunctionValue(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := sharedmisc.UnwrapExpression(expression)
	for depth := 0; depth < maximumCallbackAliases; depth++ {
		if !ast.IsIdentifier(value) && !ast.IsPropertyAccessExpression(value) {
			break
		}
		var binding *ast.Symbol
		if ast.IsIdentifier(value) {
			binding = typeChecker.GetSymbolAtLocation(value)
		} else {
			binding = namespaceFunctionBinding(value, typeChecker)
		}
		if binding == nil {
			return nil
		}
		target := binding
		if coresyntaxast.HasBitMask(binding.Flags, ast.SymbolFlagsAlias, ast.SymbolFlagsAlias) {
			target = typeChecker.GetAliasedSymbol(binding)
		}
		declaration := target.ValueDeclaration
		if declaration == nil ||
			!ast.IsVariableDeclaration(declaration) ||
			!coresyntaxast.IsConstDeclaration(declaration) ||
			declaration.Initializer() == nil ||
			ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
			return nil
		}
		value = sharedmisc.UnwrapExpression(declaration.Initializer())
	}
	return inlineHandler(value)
}

// forwardedWrapperBody is the body expression of a factory or middleware: nil for anything else.
func forwardedWrapperBody(factory *ast.Node) *ast.Node {
	if !(ast.IsArrowFunction(factory) || ast.IsFunctionExpression(factory)) {
		return nil
	}
	body := factory.Body()
	if !ast.IsBlock(body) {
		return body
	}
	statements := tsx.Statements(body)
	if len(statements) != 1 {
		return nil
	}
	statement := statements[0]
	if ast.IsReturnStatement(statement) {
		return statement.Expression()
	}
	if ast.IsExpressionStatement(statement) {
		return statement.Expression()
	}
	return nil
}

// ForwardedHandler is forwardedHandler (exported by the TS file, used by cookie-csrf-middleware.ts): inline handlers,
// zero-arg handler factories, and transparent local wrappers whose returned middleware directly forwards its request
// to the callback, including Promise.resolve(callback(req, res, next)).catch(next). Nil when undefined.
func ForwardedHandler(argument *ast.Node, typeChecker *checker.Checker) *ast.Node {
	direct := resolveCallback(argument, typeChecker)
	if direct != nil {
		return direct
	}
	if !ast.IsCallExpression(argument) || len(tsx.Arguments(argument)) != 1 {
		return nil
	}
	wrapped := sharedmisc.UnwrapExpression(tsx.Arguments(argument)[0])
	callback := resolveCallback(wrapped, typeChecker)
	if callback == nil && !ast.IsIdentifier(wrapped) {
		return nil
	}
	factory := immutableFunctionValue(argument.Expression(), typeChecker)
	if factory == nil {
		return nil
	}
	factoryParameter := firstRuntimeParameter(factory)
	if factoryParameter == nil {
		return nil
	}
	body := forwardedWrapperBody(factory)
	var middleware *ast.Node
	if body != nil {
		middleware = inlineHandler(body)
	}
	if middleware == nil {
		return nil
	}
	parameters := runtimeParameters(middleware)
	var request *ast.Node
	if len(parameters) > 0 {
		request = parameters[0]
	}
	// Express uses a separate dispatch path for four-argument error middleware.
	if request == nil ||
		(len(parameters) >= 4 && !slices.ContainsFunc(parameters[:4], func(parameter *ast.Node) bool {
			return parameter.Initializer() != nil || parameter.AsParameterDeclaration().DotDotDotToken != nil
		})) {
		return nil
	}
	inner := forwardedWrapperBody(middleware)
	if inner == nil {
		return nil
	}
	value := sharedmisc.UnwrapExpression(inner)
	if ast.IsVoidExpression(value) {
		value = sharedmisc.UnwrapExpression(value.Expression())
	}
	if ast.IsCallExpression(value) &&
		ast.IsPropertyAccessExpression(value.Expression()) &&
		value.Expression().Name().Text() == "catch" {
		value = sharedmisc.UnwrapExpression(value.Expression().Expression())
	}
	if ast.IsCallExpression(value) &&
		ast.IsPropertyAccessExpression(value.Expression()) &&
		value.Expression().Name().Text() == "resolve" &&
		coresyntaxast.IsUnshadowedGlobal(value.Expression().Expression(), "Promise", typeChecker) &&
		len(tsx.Arguments(value)) == 1 {
		value = sharedmisc.UnwrapExpression(tsx.Arguments(value)[0])
	}
	if !ast.IsCallExpression(value) || !ast.IsIdentifier(value.Expression()) || len(tsx.Arguments(value)) == 0 {
		return nil
	}
	if astkit.ValueDeclaration(value.Expression(), typeChecker) != factoryParameter ||
		astkit.ValueDeclaration(tsx.Arguments(value)[0], typeChecker) != request {
		return nil
	}
	if callback != nil {
		return callback
	}
	if ast.IsIdentifier(wrapped) {
		return immutableFunctionValue(wrapped, typeChecker)
	}
	return nil
}

func requestCookie(value *ast.Node, request *ast.Node, typeChecker *checker.Checker) bool {
	access := sharedmisc.UnwrapExpression(value)
	if !(ast.IsElementAccessExpression(access) || ast.IsPropertyAccessExpression(access)) {
		return false
	}
	store := sharedmisc.UnwrapExpression(access.Expression())
	return ast.IsPropertyAccessExpression(store) &&
		(store.Name().Text() == "cookies" || store.Name().Text() == "signedCookies") &&
		ast.IsIdentifier(store.Expression()) &&
		astkit.ValueDeclaration(store.Expression(), typeChecker) == request
}

// Follow a directly returned request cookie through one local helper and an optional immutable
// token binding. A helper that only reads a cookie while returning a body credential is unrelated.
func credentialSource(expression *ast.Node, request *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsIdentifier(value) {
		initial := astkit.ValueDeclaration(value, typeChecker)
		if initial == nil ||
			!ast.IsVariableDeclaration(initial) ||
			initial.Parent.Flags&ast.NodeFlagsConst == 0 ||
			initial.Initializer() == nil {
			return false
		}
		value = sharedmisc.UnwrapExpression(initial.Initializer())
	}
	if requestCookie(value, request, typeChecker) {
		return true
	}
	if !ast.IsCallExpression(value) ||
		len(tsx.Arguments(value)) == 0 ||
		astkit.ValueDeclaration(tsx.Arguments(value)[0], typeChecker) != request {
		return false
	}
	helper := astkit.ResolvedDeclaration(value, typeChecker)
	if helper == nil || !ast.IsFunctionDeclaration(helper) || helper.Body() == nil || len(tsx.Parameters(helper)) == 0 {
		return false
	}
	parameter := tsx.Parameters(helper)[0]
	var returnsCookie func(node *ast.Node) bool
	returnsCookie = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsReturnStatement(node) {
			return node.Expression() != nil && requestCookie(node.Expression(), parameter, typeChecker)
		}
		return tsx.ForEachChildUntil(node, returnsCookie)
	}
	return returnsCookie(helper.Body())
}

// ConsumesCookieCredential is consumesCookieCredential.
func ConsumesCookieCredential(argument *ast.Node, typeChecker *checker.Checker) bool {
	handler := ForwardedHandler(argument, typeChecker)
	if handler == nil {
		return false
	}
	request := firstRuntimeParameter(handler)
	if request == nil {
		return false
	}
	consumes := func(call *ast.Node, request *ast.Node) bool {
		callee := tsx.Unreparse(call.Expression())
		callArguments := tsx.Arguments(call)
		if !ast.IsPropertyAccessExpression(callee) ||
			!slices.Contains([]string{"logout", "refresh", "authenticate"}, callee.Name().Text()) ||
			!ast.IsIdentifier(tsx.Unreparse(callee.Expression())) ||
			len(callArguments) == 0 ||
			!credentialSource(callArguments[0], request, typeChecker) {
			return false
		}
		receiver := astkit.ValueDeclaration(tsx.Unreparse(callee.Expression()), typeChecker)
		if receiver == nil || !ast.IsVariableDeclaration(receiver) || receiver.Parent.Flags&ast.NodeFlagsConst == 0 {
			return false
		}
		service := tsx.Unreparse(receiver.Initializer())
		if service == nil || !ast.IsNewExpression(service) || !ast.IsIdentifier(tsx.Unreparse(service.Expression())) {
			return false
		}
		serviceName := tsx.Unreparse(service.Expression()).Text()
		return serviceName == "AuthService" || serviceName == "AuthenticationService" || serviceName == "SessionService"
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsCallExpression(node) && consumes(node, request) {
			return true
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(handler.Body())
}

var SessionIdentityPattern = jsre.MustCompile(`^(?:user|userId|account|accountId|passport)$`, "i")

// `__Host-` and `__Secure-` are browser-enforced prefixes that keep the name's meaning.
var CredentialCookiePattern = jsre.MustCompile(
	`^(?:__(?:Host|Secure)-)?(?:session(?:id)?|sid|auth(?:token)?|(?:access|refresh)[_-]?token|jwt|token)$`, "i")

func isExitsStatement(node *ast.Node) bool {
	if node == nil {
		return false
	}
	if ast.IsReturnStatement(node) || ast.IsThrowStatement(node) {
		return true
	}
	return ast.IsBlock(node) && slices.ContainsFunc(tsx.Statements(node), func(statement *ast.Node) bool {
		return ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement)
	})
}

// cookieCredentialReadName is the cookie key a request read names; nil stands for undefined.
func cookieCredentialReadName(expression *ast.Node, request *ast.Node, typeChecker *checker.Checker) *string {
	access := sharedmisc.UnwrapExpression(expression)
	if !requestCookie(access, request, typeChecker) {
		return nil
	}
	if !(ast.IsPropertyAccessExpression(access) || ast.IsElementAccessExpression(access)) {
		return nil
	}
	return MemberKeyText(access, typeChecker)
}

// The value is the credential cookie itself or the direct result of a call that receives it, such
// as `sessions.get(req.cookies.token)`; a cookie nested in an unrelated write does not count.
func derivesFromCredentialCookie(expression *ast.Node, request *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsAwaitExpression(value) {
		value = sharedmisc.UnwrapExpression(value.Expression())
	}
	candidates := []*ast.Node{value}
	if ast.IsCallExpression(value) {
		candidates = tsx.Arguments(value)
	}
	return slices.ContainsFunc(candidates, func(candidate *ast.Node) bool {
		name := cookieCredentialReadName(candidate, request, typeChecker)
		return name != nil && CredentialCookiePattern.Test(*name)
	})
}

// GuardsOnCookieIdentity is guardsOnCookieIdentity: a leading rejection based on the handler's request parameter
// distinguishes a credential read from merely issuing a response cookie. Other handler shapes keep contextual
// guidance. handlerArg may be nil.
func GuardsOnCookieIdentity(handlerArg *ast.Node, typeChecker *checker.Checker) bool {
	var handler *ast.Node
	if handlerArg != nil {
		handler = ForwardedHandler(handlerArg, typeChecker)
	}
	if handler == nil || !ast.IsBlock(handler.Body()) {
		return false
	}
	request := firstRuntimeParameter(handler)
	if request == nil || !ast.IsIdentifier(request.Name()) {
		return false
	}
	statements := tsx.Statements(handler.Body())
	var first, second *ast.Node
	if len(statements) > 0 {
		first = statements[0]
	}
	if len(statements) > 1 {
		second = statements[1]
	}
	if first != nil &&
		ast.IsVariableStatement(first) &&
		len(first.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes) == 1 &&
		second != nil &&
		ast.IsIfStatement(second) &&
		isExitsStatement(second.AsIfStatement().ThenStatement) {
		declaration := first.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
		condition := sharedmisc.UnwrapExpression(second.AsIfStatement().Expression)
		if ast.IsIdentifier(declaration.Name()) &&
			declaration.Initializer() != nil &&
			derivesFromCredentialCookie(declaration.Initializer(), request, typeChecker) &&
			ast.IsPrefixUnaryExpression(condition) &&
			condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken &&
			ast.IsIdentifier(sharedmisc.UnwrapExpression(condition.AsPrefixUnaryExpression().Operand)) &&
			astkit.ValueDeclaration(sharedmisc.UnwrapExpression(condition.AsPrefixUnaryExpression().Operand), typeChecker) == declaration {
			return true
		}
	}
	guard := first
	if guard == nil || !ast.IsIfStatement(guard) || !isExitsStatement(guard.AsIfStatement().ThenStatement) {
		return false
	}
	condition := sharedmisc.UnwrapExpression(guard.AsIfStatement().Expression)
	if !ast.IsPrefixUnaryExpression(condition) || condition.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken {
		return false
	}
	field := sharedmisc.UnwrapExpression(condition.AsPrefixUnaryExpression().Operand)
	if !(ast.IsPropertyAccessExpression(field) || ast.IsElementAccessExpression(field)) {
		return false
	}
	store := sharedmisc.UnwrapExpression(field.Expression())
	if !ast.IsPropertyAccessExpression(store) || !ast.IsIdentifier(store.Expression()) {
		return false
	}
	if astkit.ValueDeclaration(store.Expression(), typeChecker) != request {
		return false
	}
	name := ""
	if keyText := MemberKeyText(field, typeChecker); keyText != nil {
		name = *keyText
	}
	storeName := store.Name().Text()
	if storeName == "session" {
		return SessionIdentityPattern.Test(name)
	}
	return (storeName == "cookies" || storeName == "signedCookies") && CredentialCookiePattern.Test(name)
}
