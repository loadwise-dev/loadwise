// express-cookie-auth-missing-csrf for Koa, Hono and NestJS: a state-changing route whose own handler
// reads the cookie session identity or a credential cookie without a CSRF defence on the route.
// Express and Fastify middleware chains are followed in cookie_csrf.go.
package requestforgeryrootcookie

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreproject"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const frameworkRuleId = "express-cookie-auth-missing-csrf"

// `del` is Koa Router's alias for `delete`.
var stateChangingMethods = map[string]bool{"post": true, "put": true, "patch": true, "delete": true, "del": true}

// Hono `on(methods, path, handler)` and Koa Router `register(path, methods, middleware)` name their methods.
var routeMethods = map[string]bool{"post": true, "put": true, "patch": true, "delete": true, "del": true, "on": true, "register": true}
var nestRouteDecorators = map[string]bool{"Post": true, "Put": true, "Patch": true, "Delete": true}
var nestRequestDecorators = map[string]bool{"Req": true, "Request": true}
var koaRouterModules = map[string]bool{"@koa/router": true, "koa-router": true}
var honoModules = map[string]bool{"hono": true, "hono/tiny": true, "hono/quick": true}

// honoCookieKeyIndex is the key's position in `getCookie(c, key)` and `getSignedCookie(c, secret, key)`.
var honoCookieKeyIndex = map[string]int{"getCookie": 1, "getSignedCookie": 2}
var chainableMethods = map[string]bool{"basePath": true, "use": true}

// The patterns below have no classes, anchors or lookaround, so Go's regexp matches like JavaScript.
var koaSessionPattern = regexp.MustCompile(`['"](?:koa-session|koa-generic-session)['"]`)
var nestCookieMiddlewarePattern = regexp.MustCompile(`['"](?:cookie-parser|express-session|cookie-session|@fastify\/cookie|@fastify\/session|@fastify\/secure-session)['"]`)

// frameworkModuleNames are in every text frameworkImportPattern matches, and much cheaper to look for.
var frameworkModuleNames = []string{"koa-router", "@koa/router", "hono", "@nestjs/common"}
var frameworkImportPattern = regexp.MustCompile(`['"](?:@koa\/router|koa-router|hono(?:\/tiny|\/quick)?|@nestjs\/common)['"]`)

const frameworkMessage = "This state-changing route reads a cookie session or credential cookie without a verified CSRF check. Add CSRF protection or set the cookie to `sameSite: \"strict\"`."

// projectEvidenceFacts is ProjectEvidence of the TypeScript.
type projectEvidenceFacts struct {
	koaSession  bool
	nestCookies bool
}

var evidenceByProgram = rule.NewKey[*projectEvidenceFacts]("requestforgeryrootcookie.evidenceByProgram")

// projectEvidence takes the rule context instead of the program: isTestSource reads the file system through it.
func projectEvidence(context *model.SecurityRuleContext) *projectEvidenceFacts {
	return evidenceByProgram.InProgram(context.Program, func() *projectEvidenceFacts {
		var sources []*ast.SourceFile
		for _, source := range context.Program.TS.GetSourceFiles() {
			if queryloopsguard.IsProjectSource(source) &&
				!seccore.IsTestSource(context.FS(), context.Scan.CurrentDirectory, source.FileName()) {
				sources = append(sources, source)
			}
		}
		return &projectEvidenceFacts{
			// A package reference only supplies context. The route itself still has to read a credential.
			koaSession: slices.ContainsFunc(sources, func(source *ast.SourceFile) bool {
				return koaSessionPattern.MatchString(source.Text())
			}),
			nestCookies: slices.ContainsFunc(sources, func(source *ast.SourceFile) bool {
				return nestCookieMiddlewarePattern.MatchString(source.Text())
			}),
		}
	})
}

func protectiveMiddleware(argument *ast.Node, typeChecker *checker.Checker, session bool) bool {
	middleware := sharedmisc.UnwrapExpression(argument)
	if !ast.IsCallExpression(middleware) && !ast.IsNewExpression(middleware) {
		return false
	}
	binding := coresyntaxast.ImportedMember(expressionOf(middleware), typeChecker)
	if moduleOf(binding) == "hono/csrf" && exportedOf(binding) == "csrf" {
		return true
	}
	if moduleOf(binding) == "koa-csrf" && exportedOf(binding) == "default" {
		return true
	}
	if !session || moduleOf(binding) != "koa-session" {
		return false
	}
	options := argumentAt(middleware, 0)
	var sameSite *ast.Node
	if options != nil && ast.IsObjectLiteralExpression(options) {
		sameSite = coreproject.OwnValue(options, "sameSite")
	}
	return sameSite != nil && ast.IsStringLiteralLike(sameSite) && jskit.ToLowerCase(sameSite.Text()) == "strict"
}

// laxKoaSession is a koa-session middleware that visibly sets SameSite=Lax.
func laxKoaSession(argument *ast.Node, typeChecker *checker.Checker) bool {
	middleware := sharedmisc.UnwrapExpression(argument)
	if !ast.IsCallExpression(middleware) && !ast.IsNewExpression(middleware) {
		return false
	}
	binding := coresyntaxast.ImportedMember(expressionOf(middleware), typeChecker)
	return moduleOf(binding) == "koa-session" && coreproject.LaxCookie(argumentAt(middleware, 0), "koa-session")
}

// mountedStatement is the result of middlewareMount: the app symbol, the mount path (hasPath false when the TypeScript
// has `undefined`) and the mounted middleware.
type mountedStatement struct {
	owner      *ast.Symbol
	path       string
	hasPath    bool
	middleware *ast.Node
}

func middlewareMount(statement *ast.Node, typeChecker *checker.Checker) *mountedStatement {
	if !ast.IsExpressionStatement(statement) || !ast.IsCallExpression(expressionOf(statement)) {
		return nil
	}
	call := expressionOf(statement)
	method, ok := coresyntaxast.MemberAccess(expressionOf(call))
	if !ok || method.Name != "use" {
		return nil
	}
	owner := typeChecker.GetSymbolAtLocation(method.Receiver)
	first, second := argumentAt(call, 0), argumentAt(call, 1)
	if owner == nil || first == nil {
		return nil
	}
	if ast.IsStringLiteralLike(first) {
		if second == nil {
			return nil
		}
		return &mountedStatement{owner: owner, path: first.Text(), hasPath: true, middleware: second}
	}
	return &mountedStatement{owner: owner, middleware: first}
}

func mountsRouter(middleware *ast.Node, target *ast.Symbol, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(middleware) {
		return false
	}
	routerRoutes, ok := coresyntaxast.MemberAccess(expressionOf(middleware))
	return ok && routerRoutes.Name == "routes" && typeChecker.GetSymbolAtLocation(routerRoutes.Receiver) == target
}

// coversPath is `['*', '/*', constantText(call.arguments[0], checker)].includes(path)`.
func coversPath(call *ast.Node, path string, typeChecker *checker.Checker) bool {
	if path == "*" || path == "/*" {
		return true
	}
	text := coreproject.ConstantText(argumentAt(call, 0), typeChecker)
	return text != nil && *text == path
}

// chainedMountDefends: `const router = new Router().use(session(...))`: the `use` calls chained onto the router's own
// declaration mount their middleware on that router before any route is added.
func chainedMountDefends(call *ast.Node, router *ast.Node, typeChecker *checker.Checker, protects func(argument *ast.Node) bool) bool {
	value := sharedmisc.UnwrapExpression(router)
	var initializer *ast.Node
	if ast.IsIdentifier(value) {
		if declaration := secmisc.ConstantDeclaration(value, typeChecker); declaration != nil {
			initializer = declaration.Initializer()
		}
	}
	var chained *ast.Node
	if initializer != nil {
		chained = sharedmisc.UnwrapExpression(initializer)
	}
	for chained != nil && ast.IsCallExpression(chained) && ast.IsPropertyAccessExpression(expressionOf(chained)) {
		if expressionOf(chained).Name().Text() == "use" {
			first, second := argumentAt(chained, 0), argumentAt(chained, 1)
			prefixed := first != nil && ast.IsStringLiteralLike(first)
			middleware := first
			if prefixed {
				middleware = second
			}
			covers := !prefixed || coversPath(call, first.Text(), typeChecker)
			if middleware != nil && covers && protects(middleware) {
				return true
			}
		}
		chained = sharedmisc.UnwrapExpression(expressionOf(expressionOf(chained)))
	}
	return false
}

func routeDefended(call *ast.Node, router *ast.Node, typeChecker *checker.Checker, protects func(argument *ast.Node) bool) bool {
	arguments := astkit.Arguments(call)
	if len(arguments) > 0 && slices.ContainsFunc(arguments[:len(arguments)-1], protects) {
		return true
	}
	if chainedMountDefends(call, router, typeChecker, protects) {
		return true
	}
	target := typeChecker.GetSymbolAtLocation(router)
	scope := tsx.FindAncestor(call, func(node *ast.Node) bool { return ast.IsBlock(node) || ast.IsSourceFile(node) })
	if target == nil || scope == nil {
		return false
	}
	defended := map[*ast.Symbol]bool{}
	for _, statement := range tsx.Statements(scope) {
		mount := middlewareMount(statement, typeChecker)
		if mount == nil {
			continue
		}
		owner, path, middleware := mount.owner, mount.path, mount.middleware
		// A Koa app can protect the router before mounting router.routes().
		if !mount.hasPath {
			if defended[owner] && mountsRouter(middleware, target, typeChecker) {
				return true
			}
		} else if owner != target || !coversPath(call, path, typeChecker) {
			continue
		}
		if !protects(middleware) {
			continue
		}
		if owner == target && statement.End() <= call.Pos() {
			return true
		}
		defended[owner] = true
	}
	return false
}

func isWritten(access *ast.Node) bool {
	parent := tsx.Parent(access)
	if ast.IsDeleteExpression(parent) {
		return true
	}
	return ast.IsBinaryExpression(parent) &&
		tsx.Unreparse(parent.AsBinaryExpression().Left) == access &&
		isAssignmentToken(parent.AsBinaryExpression().OperatorToken.Kind)
}

func refersTo(expression *ast.Node, parameter *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(expression)
	return ast.IsIdentifier(value) && astkit.ValueDeclaration(value, typeChecker) == parameter
}

// bindingKey is the static key of a binding element; ok is false where the TypeScript returns undefined.
func bindingKey(element *ast.Node) (key string, ok bool) {
	bindingElement := element.AsBindingElement()
	name := bindingElement.PropertyName
	if name == nil && ast.IsIdentifier(element.Name()) {
		name = element.Name()
	}
	if bindingElement.DotDotDotToken != nil || name == nil {
		return "", false
	}
	return coresyntaxast.StaticPropertyName(name, nil)
}

// aliasedStore is the property a `const` name holds: `const session = ctx.session` or `const { session } = ctx`,
// whose owner `isOwner` accepts. "" is the TypeScript `undefined`.
func aliasedStore(identifier *ast.Node, isOwner func(expression *ast.Node) bool, typeChecker *checker.Checker) string {
	if !ast.IsIdentifier(identifier) {
		return ""
	}
	declaration := astkit.ValueDeclaration(identifier, typeChecker)
	if declaration != nil && ast.IsBindingElement(declaration) {
		variable := declaration.Parent.Parent
		if !ast.IsObjectBindingPattern(declaration.Parent) || !ast.IsVariableDeclaration(variable) {
			return ""
		}
		if variable.Parent.Flags&ast.NodeFlagsConst == 0 || variable.Initializer() == nil {
			return ""
		}
		if isOwner(tsx.Unreparse(variable.Initializer())) {
			key, _ := bindingKey(declaration)
			return key
		}
		return ""
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return ""
	}
	var initializer *ast.Node
	if declaration.Initializer() != nil {
		initializer = sharedmisc.UnwrapExpression(declaration.Initializer())
	}
	if initializer != nil && ast.IsPropertyAccessExpression(initializer) && isOwner(expressionOf(initializer)) {
		return initializer.Name().Text()
	}
	return ""
}

// storeOf is the name of the `<owner>.<store>` property an expression reads directly or through a `const` alias.
func storeOf(expression *ast.Node, isOwner func(expression *ast.Node) bool, typeChecker *checker.Checker) string {
	store := sharedmisc.UnwrapExpression(expression)
	if ast.IsPropertyAccessExpression(store) {
		if isOwner(expressionOf(store)) {
			return store.Name().Text()
		}
		return ""
	}
	return aliasedStore(store, isOwner, typeChecker)
}

// readsIdentity: `<session>.userId` read (not written), or `const { userId } = <session>`, where `session` is the
// session object.
func readsIdentity(node *ast.Node, isSession func(expression *ast.Node) bool, typeChecker *checker.Checker) bool {
	if ast.IsVariableDeclaration(node) && ast.IsObjectBindingPattern(node.Name()) {
		return node.Initializer() != nil &&
			isSession(tsx.Unreparse(node.Initializer())) &&
			slices.ContainsFunc(node.Name().Elements(), func(element *ast.Node) bool {
				key, _ := bindingKey(element)
				return coreproject.SessionIdentityPattern.Test(key)
			})
	}
	if !ast.IsPropertyAccessExpression(node) && !ast.IsElementAccessExpression(node) {
		return false
	}
	if isWritten(node) || !isSession(expressionOf(node)) {
		return false
	}
	return coreproject.SessionIdentityPattern.Test(memberKeyTextOrEmpty(node, typeChecker))
}

// memberKeyTextOrEmpty is `memberKeyText(node, checker) ?? ”`.
func memberKeyTextOrEmpty(node *ast.Node, typeChecker *checker.Checker) string {
	if text := coreproject.MemberKeyText(node, typeChecker); text != nil {
		return *text
	}
	return ""
}

// constantTextOrEmpty is `constantText(key, checker) ?? ”`.
func constantTextOrEmpty(key *ast.Node, typeChecker *checker.Checker) string {
	if text := coreproject.ConstantText(key, typeChecker); text != nil {
		return *text
	}
	return ""
}

// readsBody: nested functions are skipped: a helper declared in the handler may never run on this route.
func readsBody(body *ast.Node, reads func(node *ast.Node) bool) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		return reads(node) || tsx.ForEachChildUntil(node, visit)
	}
	return body != nil && (reads(body) || tsx.ForEachChildUntil(body, visit))
}

func inlineHandler(argument *ast.Node) *ast.Node {
	var value *ast.Node
	if argument != nil {
		value = sharedmisc.UnwrapExpression(argument)
	}
	if value != nil && (ast.IsArrowFunction(value) || ast.IsFunctionExpression(value)) {
		return value
	}
	return nil
}

func constructedFrom(receiver *ast.Node, typeChecker *checker.Checker, modules map[string]bool) bool {
	value := sharedmisc.UnwrapExpression(receiver)
	var initializer *ast.Node
	if ast.IsIdentifier(value) {
		if declaration := secmisc.ConstantDeclaration(value, typeChecker); declaration != nil {
			initializer = declaration.Initializer()
		}
	}
	var created *ast.Node
	if initializer != nil {
		created = sharedmisc.UnwrapExpression(initializer)
	}
	// `new Hono().basePath('/api')` and `new Router().use(...)` return the same kind of app.
	for created != nil &&
		ast.IsCallExpression(created) &&
		ast.IsPropertyAccessExpression(expressionOf(created)) &&
		chainableMethods[expressionOf(created).Name().Text()] {
		created = sharedmisc.UnwrapExpression(expressionOf(expressionOf(created)))
	}
	if created == nil || !ast.IsNewExpression(created) || !ast.IsIdentifier(expressionOf(created)) {
		return false
	}
	return modules[moduleOf(securitybindings.ImportedFrom(expressionOf(created), typeChecker))]
}

func credentialKey(key *ast.Node, typeChecker *checker.Checker) bool {
	return coreproject.CredentialCookiePattern.Test(constantTextOrEmpty(key, typeChecker))
}

// koaHandlerReadsCredential: Koa: `ctx.session.userId` behind koa-session, or `ctx.cookies.get('session')`, also
// through a `const` alias of `ctx.session` or `ctx.cookies`. The result is "cookie", "session" or "" (undefined).
func koaHandlerReadsCredential(contextParameter *ast.Node, body *ast.Node, context *model.SecurityRuleContext) string {
	typeChecker := context.Checker
	isContext := func(expression *ast.Node) bool { return refersTo(expression, contextParameter, typeChecker) }
	isSession := func(expression *ast.Node) bool { return storeOf(expression, isContext, typeChecker) == "session" }
	cookie := readsBody(body, func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(expressionOf(node)) {
			return false
		}
		return expressionOf(node).Name().Text() == "get" &&
			storeOf(expressionOf(expressionOf(node)), isContext, typeChecker) == "cookies" &&
			credentialKey(argumentAt(node, 0), typeChecker)
	})
	if cookie {
		return "cookie"
	}
	if projectEvidence(context).koaSession && readsBody(body, func(node *ast.Node) bool { return readsIdentity(node, isSession, typeChecker) }) {
		return "session"
	}
	return ""
}

// honoCookieExport: `getCookie` or `cookies.getCookie` with `import * as cookies from 'hono/cookie'`. "" is the
// TypeScript `undefined`.
func honoCookieExport(callee *ast.Node, typeChecker *checker.Checker) string {
	value := sharedmisc.UnwrapExpression(callee)
	if ast.IsIdentifier(value) {
		binding := securitybindings.ImportedFrom(value, typeChecker)
		if moduleOf(binding) == "hono/cookie" {
			return exportedOf(binding)
		}
		return ""
	}
	if !ast.IsPropertyAccessExpression(value) || !ast.IsIdentifier(expressionOf(value)) {
		return ""
	}
	namespace := securitybindings.ImportedFrom(expressionOf(value), typeChecker)
	if moduleOf(namespace) == "hono/cookie" && exportedOf(namespace) == "*" {
		return value.Name().Text()
	}
	return ""
}

// honoHandlerReadsCredential: Hono: `getCookie(c, 'session')` or `getSignedCookie(c, secret, 'session')` from hono/cookie.
func honoHandlerReadsCredential(contextParameter *ast.Node, body *ast.Node, typeChecker *checker.Checker) bool {
	return readsBody(body, func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) {
			return false
		}
		keyIndex, known := honoCookieKeyIndex[honoCookieExport(expressionOf(node), typeChecker)]
		return known &&
			credentialKey(argumentAt(node, keyIndex), typeChecker) &&
			refersTo(argumentAt(node, 0), contextParameter, typeChecker)
	})
}

func changesState(methods *ast.Node, typeChecker *checker.Checker) bool {
	var value *ast.Node
	if methods != nil {
		value = sharedmisc.UnwrapExpression(methods)
	}
	if value == nil {
		return false
	}
	var initializer *ast.Node
	if ast.IsIdentifier(value) {
		if declaration := secmisc.ConstantDeclaration(value, typeChecker); declaration != nil && declaration.Initializer() != nil {
			initializer = sharedmisc.UnwrapExpression(declaration.Initializer())
		}
	}
	array := initializer
	if array == nil {
		array = value
	}
	names := []*ast.Node{value}
	if ast.IsArrayLiteralExpression(array) {
		names = array.Elements()
	}
	return slices.ContainsFunc(names, func(name *ast.Node) bool {
		return stateChangingMethods[jskit.ToLowerCase(constantTextOrEmpty(name, typeChecker))]
	})
}

func isRoutePath(path *ast.Node) bool {
	var value *ast.Node
	if path != nil {
		value = sharedmisc.UnwrapExpression(path)
	}
	return value != nil && (ast.IsStringLiteralLike(value) || ast.IsArrayLiteralExpression(value))
}

// routeFramework is the 'koa' | 'hono' union of the TypeScript; "" is no framework.
type routeFramework string

const (
	routeFrameworkKoa  routeFramework = "koa"
	routeFrameworkHono routeFramework = "hono"
)

// routeHandler is the inline handler of a state-changing route: `post(path, ..., handler)`, Hono
// `on(methods, path, ..., handler)` or Koa Router `register(path, methods, middleware)`.
func routeHandler(call *ast.Node, method string, framework routeFramework, typeChecker *checker.Checker) *ast.Node {
	arguments := astkit.Arguments(call)
	first, second, third := argumentAt(call, 0), argumentAt(call, 1), argumentAt(call, 2)
	if stateChangingMethods[method] {
		if len(arguments) >= 2 && first != nil && ast.IsStringLiteralLike(first) {
			return inlineHandler(lastOf(arguments))
		}
		return nil
	}
	if method == "on" && framework == routeFrameworkHono {
		if len(arguments) >= 3 && changesState(first, typeChecker) && isRoutePath(second) {
			return inlineHandler(lastOf(arguments))
		}
		return nil
	}
	if method != "register" || framework != routeFrameworkKoa || !isRoutePath(first) || !changesState(second, typeChecker) {
		return nil
	}
	var middleware *ast.Node
	if third != nil {
		middleware = sharedmisc.UnwrapExpression(third)
	}
	if middleware != nil && ast.IsArrayLiteralExpression(middleware) {
		return inlineHandler(lastOf(middleware.Elements()))
	}
	return inlineHandler(middleware)
}

// routeFindingResult is `{ contextualReason?: string }`: contextualReason is "" when undefined.
type routeFindingResult struct {
	contextualReason string
}

// routeFinding is the finding for a route that reads a credential without a defence; contextualReason is set when
// only a SameSite=Lax koa-session cookie covers it. Nil is the TypeScript `undefined`.
func routeFinding(call *ast.Node, context *model.SecurityRuleContext) *routeFindingResult {
	callee := sharedmisc.UnwrapExpression(expressionOf(call))
	if !ast.IsPropertyAccessExpression(callee) || !routeMethods[callee.Name().Text()] {
		return nil
	}
	var framework routeFramework
	if constructedFrom(expressionOf(callee), context.Checker, koaRouterModules) {
		framework = routeFrameworkKoa
	} else if constructedFrom(expressionOf(callee), context.Checker, honoModules) {
		framework = routeFrameworkHono
	}
	if framework == "" {
		return nil
	}
	handler := routeHandler(call, callee.Name().Text(), framework, context.Checker)
	if handler == nil {
		return nil
	}
	handlerParameters := tsx.Parameters(handler)
	if len(handlerParameters) == 0 {
		return nil
	}
	contextParameter := handlerParameters[0]
	var credential string
	if framework == routeFrameworkKoa {
		credential = koaHandlerReadsCredential(contextParameter, handler.Body(), context)
	} else if honoHandlerReadsCredential(contextParameter, handler.Body(), context.Checker) {
		credential = "cookie"
	}
	if credential == "" {
		return nil
	}
	session := credential == "session"
	if routeDefended(call, expressionOf(callee), context.Checker, func(argument *ast.Node) bool {
		return protectiveMiddleware(argument, context.Checker, session)
	}) {
		return nil
	}
	laxCovered := session &&
		routeDefended(call, expressionOf(callee), context.Checker, func(argument *ast.Node) bool {
			return laxKoaSession(argument, context.Checker)
		})
	if laxCovered {
		return &routeFindingResult{contextualReason: coreproject.LaxReason}
	}
	return &routeFindingResult{}
}

// nestDecoratorName is the `@nestjs/common` export a decorator calls; "" is the TypeScript `undefined`.
func nestDecoratorName(node *ast.Node, typeChecker *checker.Checker) string {
	if !ast.IsDecorator(node) {
		return ""
	}
	call := sharedmisc.UnwrapExpression(expressionOf(node))
	if !ast.IsCallExpression(call) || !ast.IsIdentifier(expressionOf(call)) {
		return ""
	}
	binding := securitybindings.ImportedFrom(expressionOf(call), typeChecker)
	if moduleOf(binding) == "@nestjs/common" {
		return exportedOf(binding)
	}
	return ""
}

func decoratorNames(node *ast.Node, typeChecker *checker.Checker) []string {
	names := []string{}
	if !ast.CanHaveDecorators(node) {
		return names
	}
	for _, decorator := range node.Decorators() {
		names = append(names, nestDecoratorName(decorator, typeChecker))
	}
	return names
}

// nestParameterReadsCredential: `@Session() session` then `session.userId`, or `@Req() req` then `req.session.userId`
// or `req.cookies.refresh_token`.
func nestParameterReadsCredential(parameter *ast.Node, body *ast.Node, typeChecker *checker.Checker) bool {
	names := decoratorNames(parameter, typeChecker)
	isParameter := func(expression *ast.Node) bool { return refersTo(expression, parameter, typeChecker) }
	if slices.Contains(names, "Session") {
		return readsBody(body, func(node *ast.Node) bool { return readsIdentity(node, isParameter, typeChecker) })
	}
	if !slices.ContainsFunc(names, func(name string) bool { return nestRequestDecorators[name] }) {
		return false
	}
	requestStore := func(expression *ast.Node) string { return storeOf(expression, isParameter, typeChecker) }
	return readsBody(body, func(node *ast.Node) bool {
		if readsIdentity(node, func(expression *ast.Node) bool { return requestStore(expression) == "session" }, typeChecker) {
			return true
		}
		if !ast.IsPropertyAccessExpression(node) && !ast.IsElementAccessExpression(node) {
			return false
		}
		if isWritten(node) {
			return false
		}
		store := requestStore(expressionOf(node))
		return (store == "cookies" || store == "signedCookies") &&
			coreproject.CredentialCookiePattern.Test(memberKeyTextOrEmpty(node, typeChecker))
	})
}

func nestRouteReadsCredential(method *ast.Node, context *model.SecurityRuleContext) bool {
	body := method.Body()
	if body == nil || !projectEvidence(context).nestCookies {
		return false
	}
	if !slices.ContainsFunc(decoratorNames(method, context.Checker), func(name string) bool { return nestRouteDecorators[name] }) {
		return false
	}
	if slices.ContainsFunc([]*ast.Node{method, tsx.Parent(method)}, func(target *ast.Node) bool {
		return hasCsrfGuard(target, context.Checker)
	}) {
		return false
	}
	return slices.ContainsFunc(tsx.Parameters(method), func(parameter *ast.Node) bool {
		return nestParameterReadsCredential(parameter, body, context.Checker)
	})
}

func isCsrfValidator(expression *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(expression) {
		return false
	}
	key := astkit.ValueDeclaration(expression, typeChecker)
	if key == nil || !ast.IsBindingElement(key) {
		return false
	}
	if name, ok := bindingKey(key); !ok || name != "validateRequest" {
		return false
	}
	if !ast.IsObjectBindingPattern(key.Parent) {
		return false
	}
	declaration := key.Parent.Parent
	if !ast.IsVariableDeclaration(declaration) || !coresyntaxast.IsImmutableVariable(declaration) {
		return false
	}
	factory := sharedmisc.UnwrapExpression(declaration.Initializer())
	if factory == nil || !ast.IsCallExpression(factory) {
		return false
	}
	binding := coresyntaxast.ImportedMember(expressionOf(factory), typeChecker)
	return moduleOf(binding) == "csrf-csrf" && exportedOf(binding) == "doubleCsrf"
}

// validatesNestRequest: a guard must return the result of validating the current HTTP request.
func validatesNestRequest(method *ast.Node, typeChecker *checker.Checker) bool {
	if modifiers := method.Modifiers(); modifiers != nil {
		if slices.ContainsFunc(modifiers.Nodes, func(modifier *ast.Node) bool { return modifier.Kind == ast.KindStaticKeyword }) {
			return false
		}
	}
	var statements []*ast.Node
	if method.Body() != nil {
		statements = tsx.Statements(method.Body())
	}
	parameters := tsx.Parameters(method)
	if len(parameters) == 0 || method.Body() == nil || len(statements) != 1 || !ast.IsReturnStatement(statements[0]) {
		return false
	}
	contextParameter := parameters[0]
	result := sharedmisc.UnwrapExpression(statements[0].Expression())
	if result == nil || !ast.IsCallExpression(result) || !isCsrfValidator(expressionOf(result), typeChecker) {
		return false
	}
	request := argumentAt(result, 0)
	if request == nil || !coresyntaxast.IsMemberCall(request) || expressionOf(request).Name().Text() != "getRequest" {
		return false
	}
	http := expressionOf(expressionOf(request))
	return coresyntaxast.IsMemberCall(http) &&
		expressionOf(http).Name().Text() == "switchToHttp" &&
		refersTo(expressionOf(expressionOf(http)), contextParameter, typeChecker)
}

func isCsrfGuard(guard *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(guard) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(guard)
	if symbol == nil {
		return false
	}
	binding := symbol
	if coresyntaxast.HasBitFlag(symbol.Flags, ast.SymbolFlagsAlias) {
		binding = typeChecker.GetAliasedSymbol(symbol)
	}
	declaration := binding.ValueDeclaration
	if declaration == nil || !ast.IsClassDeclaration(declaration) {
		return false
	}
	return slices.ContainsFunc(declaration.Members(), func(member *ast.Node) bool {
		if !ast.IsMethodDeclaration(member) {
			return false
		}
		name, ok := coresyntaxast.StaticPropertyName(member.Name(), nil)
		return ok && name == "canActivate" && validatesNestRequest(member, typeChecker)
	})
}

func hasCsrfGuard(target *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.CanHaveDecorators(target) {
		return false
	}
	return slices.ContainsFunc(target.Decorators(), func(decorator *ast.Node) bool {
		if nestDecoratorName(decorator, typeChecker) != "UseGuards" || !ast.IsCallExpression(expressionOf(decorator)) {
			return false
		}
		return slices.ContainsFunc(astkit.Arguments(expressionOf(decorator)), func(guard *ast.Node) bool {
			return isCsrfGuard(guard, typeChecker)
		})
	})
}

// reportTarget is `{ target: Node; contextualReason?: string }`.
type reportTarget struct {
	target           *ast.Node
	contextualReason string
}

func reportNode(node *ast.Node, context *model.SecurityRuleContext) *reportTarget {
	if ast.IsCallExpression(node) {
		finding := routeFinding(node, context)
		if finding == nil {
			return nil
		}
		return &reportTarget{target: node, contextualReason: finding.contextualReason}
	}
	if ast.IsMethodDeclaration(node) && nestRouteReadsCredential(node, context) {
		return &reportTarget{target: node.Name()}
	}
	return nil
}

func CheckFrameworkCookieAuthCsrf(sourceFile *ast.SourceFile, context *model.SecurityRuleContext) {
	if !secexposure.FileMentions(sourceFile, frameworkModuleNames) || !frameworkImportPattern.MatchString(sourceFile.Text()) {
		return
	}
	if seccore.IsTestSource(context.FS(), context.Scan.CurrentDirectory, sourceFile.FileName()) {
		return
	}
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		if report := reportNode(node, context); report != nil {
			context.Report(report.target, frameworkRuleId, frameworkMessage, report.contextualReason, nil)
		}
		return false
	}, nil)
}
