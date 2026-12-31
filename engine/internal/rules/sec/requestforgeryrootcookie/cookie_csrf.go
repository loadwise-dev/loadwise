package requestforgeryrootcookie

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreproject"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindingsexpress"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var routes = map[string]bool{"post": true, "put": true, "patch": true, "delete": true}

// expressAppParameter returns the ParameterDeclaration of `app: Express` or `app: ReturnType<typeof express>`, or
// nil.
func expressAppParameter(identifier *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	declaration := astkit.ValueDeclaration(identifier, context.Checker)
	if declaration == nil || !ast.IsParameterDeclaration(declaration) {
		return nil
	}
	declaredType := tsx.DeclaredType(declaration)
	if declaredType == nil {
		return nil
	}
	if !ast.IsTypeReferenceNode(declaredType) || !ast.IsIdentifier(declaredType.AsTypeReferenceNode().TypeName) {
		return nil
	}
	typeName := declaredType.AsTypeReferenceNode().TypeName
	typeArguments := declaredType.TypeArguments()
	if typeName.Text() == "ReturnType" && len(typeArguments) == 1 {
		inner := typeArguments[0]
		if ast.IsTypeQueryNode(inner) && ast.IsIdentifier(inner.AsTypeQueryNode().ExprName) {
			binding := securitybindings.ImportedFrom(inner.AsTypeQueryNode().ExprName, context.Checker)
			if moduleOf(binding) == "express" && (exportedOf(binding) == "*" || exportedOf(binding) == "default") {
				return declaration
			}
		}
	}
	binding := securitybindings.ImportedFrom(typeName, context.Checker)
	if moduleOf(binding) == "express" && (exportedOf(binding) == "Express" || exportedOf(binding) == "Router") {
		return declaration
	}
	return nil
}

// routerBinding is the VariableDeclaration or ParameterDeclaration of the router a route or mount call is made on,
// or nil.
func routerBinding(call *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	callee := sharedmisc.UnwrapExpression(expressionOf(call))
	if !ast.IsPropertyAccessExpression(callee) || !ast.IsIdentifier(expressionOf(callee)) {
		return nil
	}
	declaration := secmisc.ConstantDeclaration(expressionOf(callee), context.Checker)
	if declaration == nil {
		return expressAppParameter(expressionOf(callee), context)
	}
	var factory *ast.Node
	if declaration.Initializer() != nil {
		factory = sharedmisc.UnwrapExpression(declaration.Initializer())
	}
	if factory == nil || !ast.IsCallExpression(factory) {
		return nil
	}
	binding := context.LibraryCall(factory)
	if binding == nil || binding.Module == nil || (*binding.Module != "express" && *binding.Module != "fastify") {
		return nil
	}
	name := ""
	if binding.Method != nil {
		name = *binding.Method
	} else if binding.Exported != nil {
		name = *binding.Exported
	}
	if name != "*" && name != "default" && name != "Router" && name != "fastify" {
		return nil
	}
	return declaration
}

// The kinds the TypeScript Mount adds to MiddlewareKind.
const (
	mountKindCsrfPlugin coreproject.MiddlewareKind = "csrf-plugin"
	mountKindTerminal   coreproject.MiddlewareKind = "terminal"
	// mountKindCustom is project-local middleware that may verify requests, such as an Origin check.
	mountKindCustom coreproject.MiddlewareKind = "custom"
)

type mount struct {
	prefix string
	kind   coreproject.MiddlewareKind
	// exact: a route handler answers only its own path, not the paths below it.
	exact bool
	// csrf is nil when undefined.
	csrf         *coreproject.CsrfCoverage
	unknownScope bool
	// lax: the session cookie visibly sets SameSite=Lax.
	lax bool
}

type applicationMiddleware struct {
	middleware          []mount
	unorderedProtection bool
}

type parentMount struct {
	prefix      string
	application *applicationMiddleware
	preceding   int
}

var parentMounts = rule.NewKey[*jskit.Map[*ast.Node, []parentMount]]("requestforgeryrootcookie.parentMounts")
var plainPath = jsre.MustCompile(`^\/[\w./~-]*$`, "")

type mountApplications map[*ast.Node]*applicationMiddleware

// cookieMiddlewareImports is `/['"](?:cookie-parser|express-session|cookie-session)['"]/`: no classes or anchors,
// so Go's regexp matches like JavaScript.
var cookieMiddlewareImports = regexp.MustCompile(`['"](?:cookie-parser|express-session|cookie-session)['"]`)

func expressApplicationOf(call *ast.Node, context *model.SecurityRuleContext) (app *ast.Node, method string, ok bool) {
	callee := expressionOf(call)
	if !ast.IsPropertyAccessExpression(callee) {
		return nil, "", false
	}
	method = callee.Name().Text()
	if method != "use" && !routes[method] {
		return nil, "", false
	}
	foundApp := routerBinding(call, context)
	if foundApp != nil && ast.IsVariableDeclaration(foundApp) {
		app = foundApp
	}
	var factory *ast.Node
	if app != nil && app.Initializer() != nil {
		factory = sharedmisc.UnwrapExpression(app.Initializer())
	}
	if app == nil || factory == nil || !ast.IsCallExpression(factory) {
		return nil, "", false
	}
	binding := context.LibraryCall(factory)
	if !libraryModuleIs(binding, "express") || (binding.Method != nil && *binding.Method != "") ||
		(exportedOfLibrary(binding) != "*" && exportedOfLibrary(binding) != "default") {
		return nil, "", false
	}
	return app, method, true
}

// exportedOfLibrary is `binding.exported ?? ”`.
func exportedOfLibrary(binding *model.LibraryCall) string {
	if binding == nil || binding.Exported == nil {
		return ""
	}
	return *binding.Exported
}

func isOrderedMount(call *ast.Node, app *ast.Node) bool {
	parent := tsx.Parent(call)
	return ast.IsExpressionStatement(parent) && app.Parent.Parent.Parent == tsx.Parent(parent)
}

func hasNonCookieKind(kinds []coreproject.MiddlewareKind) bool {
	return slices.ContainsFunc(kinds, func(kind coreproject.MiddlewareKind) bool {
		return kind != coreproject.MiddlewareKindCookie
	})
}

func recordRouteMount(call *ast.Node, method string, application *applicationMiddleware, isOrdered bool, context *model.SecurityRuleContext) {
	arguments := astkit.Arguments(call)
	routeArguments := arguments[min(1, len(arguments)):]
	// A route-level check can run before a mounted router's matching handler, so its order is unknown.
	if !application.unorderedProtection {
		application.unorderedProtection = slices.ContainsFunc(routeArguments, func(argument *ast.Node) bool {
			return hasNonCookieKind(coreproject.MiddlewareKinds(argument, context, method))
		})
	}
	if !slices.ContainsFunc(routeArguments, coreproject.EndsChain) {
		return
	}
	// A terminal handler answers its path before any router mounted after it. Its method is not compared, so a
	// different method keeps the contextual note instead of a default-level finding.
	routePath := argumentAt(call, 0)
	if isOrdered && routePath != nil && ast.IsStringLiteralLike(routePath) {
		application.middleware = append(application.middleware, mount{prefix: routePath.Text(), kind: mountKindTerminal, exact: true})
	} else {
		application.unorderedProtection = true
	}
}

func recordParentMount(call *ast.Node, application *applicationMiddleware, index *jskit.Map[*ast.Node, []parentMount], context *model.SecurityRuleContext) {
	arguments := astkit.Arguments(call)
	if len(arguments) != 2 || !ast.IsStringLiteralLike(arguments[0]) || !plainPath.Test(arguments[0].Text()) {
		return
	}
	router := coreproject.ImportedRouter(arguments[1], context)
	if router == nil || len(application.middleware) == 0 {
		return
	}
	parents, _ := index.Get(router)
	parents = append(parents, parentMount{prefix: arguments[0].Text(), application: application, preceding: len(application.middleware)})
	index.Set(router, parents)
}

// trimTrailingSlash is `text.replace(/\/$/, ”)`.
func trimTrailingSlash(text string) string {
	return strings.TrimSuffix(text, "/")
}

// mountPrefixOf is `text.replace(/\/$/, ”) || '/'`.
func mountPrefixOf(text string) string {
	if trimmed := trimTrailingSlash(text); trimmed != "" {
		return trimmed
	}
	return "/"
}

func recordUseMount(call *ast.Node, app *ast.Node, application *applicationMiddleware, index *jskit.Map[*ast.Node, []parentMount], context *model.SecurityRuleContext) {
	additions := mountedMiddleware(call, "use", app, context)
	if !isOrderedMount(call, app) {
		if !application.unorderedProtection {
			application.unorderedProtection = slices.ContainsFunc(additions, func(entry mount) bool {
				return entry.kind != coreproject.MiddlewareKindCookie
			})
		}
		return
	}
	arguments := astkit.Arguments(call)
	prefix := argumentAt(call, 0)
	recordParentMount(call, application, index, context)
	scoped := prefix != nil && ast.IsStringLiteralLike(prefix)
	handlerCount := 1
	skipped := 0
	if scoped {
		handlerCount = 2
		skipped = 1
	}
	oneHandler := len(arguments) == handlerCount
	for _, addition := range additions {
		if addition.kind != coreproject.MiddlewareKindCookie || oneHandler {
			application.middleware = append(application.middleware, addition)
		}
	}
	if !slices.ContainsFunc(arguments[min(skipped, len(arguments)):], coreproject.EndsChain) {
		return
	}
	mountPrefix := "/"
	if scoped {
		mountPrefix = mountPrefixOf(prefix.Text())
	}
	application.middleware = append(application.middleware, mount{prefix: mountPrefix, kind: mountKindTerminal})
}

func registerMount(call *ast.Node, apps mountApplications, index *jskit.Map[*ast.Node, []parentMount], context *model.SecurityRuleContext) {
	app, method, found := expressApplicationOf(call, context)
	if !found {
		return
	}
	application := apps[app]
	if application == nil {
		application = &applicationMiddleware{}
	}
	apps[app] = application
	if method != "use" {
		recordRouteMount(call, method, application, isOrderedMount(call, app), context)
	} else {
		recordUseMount(call, app, application, index, context)
	}
}

func mountsCookieMiddleware(source *ast.SourceFile, context *model.SecurityRuleContext) bool {
	return queryloopsguard.IsProjectSource(source) &&
		cookieMiddlewareImports.MatchString(source.Text()) &&
		!seccore.IsTestSource(context.FS(), context.Scan.CurrentDirectory, source.FileName())
}

func indexSourceMounts(source *ast.SourceFile, index *jskit.Map[*ast.Node, []parentMount], context *model.SecurityRuleContext) {
	apps := mountApplications{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			registerMount(node, apps, index, context)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(source.AsNode())
}

// parentMountIndex indexes direct default imports mounted on an Express application. Registrations in other blocks
// cannot establish an unconditional order. Each mount shares its block's list up to that statement.
func parentMountIndex(context *model.SecurityRuleContext) *jskit.Map[*ast.Node, []parentMount] {
	return parentMounts.InProgram(context.Program, func() *jskit.Map[*ast.Node, []parentMount] {
		index := jskit.NewMap[*ast.Node, []parentMount]()
		for _, source := range context.Program.TS.GetSourceFiles() {
			if mountsCookieMiddleware(source, context) {
				indexSourceMounts(source, index, context)
			}
		}
		return index
	})
}

func matchesPrefix(path string, prefix string) bool {
	return prefix == "/" || path == prefix || strings.HasPrefix(path, prefix+"/")
}

var factoryRouterScopes = rule.NewKey[map[*ast.Node]bool]("requestforgeryrootcookie.factoryRouterScopes")

func usesInjectedMiddleware(argument *ast.Node, parameters map[*ast.Node]bool, context *model.SecurityRuleContext) bool {
	value := sharedmisc.UnwrapExpression(argument)
	if ast.IsArrayLiteralExpression(value) {
		return slices.ContainsFunc(value.Elements(), func(element *ast.Node) bool {
			return usesInjectedMiddleware(element, parameters, context)
		})
	}
	var declaration *ast.Node
	if ast.IsIdentifier(value) {
		declaration = astkit.ValueDeclaration(value, context.Checker)
	}
	return declaration != nil && parameters[declaration]
}

func factoryRouterProtected(factory *ast.Node, child *ast.Node, context *model.SecurityRuleContext) bool {
	if factory.Body() == nil {
		return false
	}
	parameters := map[*ast.Node]bool{}
	for _, parameter := range tsx.Parameters(factory) {
		parameters[parameter] = true
	}
	protectedRoutes := map[string]bool{}
	protectedRouter := false
	relmisc.WalkNodes(factory.Body(), func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(expressionOf(node)) {
			return false
		}
		if routerBinding(node, context) != child {
			return false
		}
		method := expressionOf(node).Name().Text()
		arguments := astkit.Arguments(node)
		if method == "use" {
			middlewareStart := 0
			if len(arguments) > 0 && ast.IsStringLiteralLike(arguments[0]) {
				middlewareStart = 1
			}
			middlewareArguments := arguments[min(middlewareStart, len(arguments)):]
			if slices.ContainsFunc(mountedMiddleware(node, "use", child, context), func(entry mount) bool {
				return entry.kind != coreproject.MiddlewareKindCookie
			}) || (len(parameters) > 0 && slices.ContainsFunc(middlewareArguments, func(argument *ast.Node) bool {
				return usesInjectedMiddleware(argument, parameters, context)
			})) {
				protectedRouter = true
				return true
			}
			return false
		}
		if !routes[method] {
			return false
		}
		if len(arguments) == 0 || !ast.IsStringLiteralLike(arguments[0]) {
			return false
		}
		key := method + ":" + arguments[0].Text()
		hasProtection := false
		for _, argument := range arguments[1:] {
			if hasNonCookieKind(coreproject.MiddlewareKinds(argument, context, method)) ||
				(len(parameters) > 0 && usesInjectedMiddleware(argument, parameters, context)) {
				hasProtection = true
			}
			if coreproject.EndsChain(argument) {
				break
			}
		}
		if hasProtection {
			protectedRoutes[key] = true
		} else if protectedRoutes[key] {
			protectedRouter = true
			return true
		}
		return false
	}, nil)
	return protectedRouter
}

// Keep source order within each router. A terminal handler only affects later mounts on that router.
func routerCallsInFile(file *ast.SourceFile, context *model.SecurityRuleContext) map[*ast.Node][]*ast.Node {
	calls := map[*ast.Node][]*ast.Node{}
	relmisc.WalkNodes(file.AsNode(), func(node *ast.Node) bool {
		if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(expressionOf(node)) {
			if router := routerBinding(node, context); router != nil {
				calls[router] = append(calls[router], node)
			}
		}
		return false
	}, nil)
	return calls
}

func unprotectedRouterFactories(router *ast.Node, calls []*ast.Node, context *model.SecurityRuleContext) []*ast.Node {
	nested := []*ast.Node{}
	protectedRouter := false
	terminated := false
	routerFile := ast.GetSourceFileOfNode(router)
	for _, node := range calls {
		method := expressionOf(node).Name().Text()
		arguments := astkit.Arguments(node)
		// A route-level check on this router runs before a factory router mounted after it, at a path not compared here.
		if method != "use" {
			if routes[method] && slices.ContainsFunc(arguments[min(1, len(arguments)):], func(argument *ast.Node) bool {
				return hasNonCookieKind(coreproject.MiddlewareKinds(argument, context, method))
			}) {
				protectedRouter = true
			}
			continue
		}
		if slices.ContainsFunc(mountedMiddleware(node, "use", router, context), func(entry mount) bool {
			return entry.kind != coreproject.MiddlewareKindCookie
		}) {
			protectedRouter = true
		}
		// A terminal handler registered earlier can end the request before a later mounted factory runs.
		if !terminated {
			nested = append(nested, securitybindingsexpress.MountedFactories(node, context.Checker)...)
		}
		if slices.ContainsFunc(arguments, coreproject.EndsChain) {
			// Inside a helper the call may run before a mount that appears earlier in the file, so the order is unknown.
			parent := tsx.Parent(node)
			if ast.IsExpressionStatement(parent) && tsx.Parent(parent) == routerFile.AsNode() {
				terminated = true
			} else {
				protectedRouter = true
			}
		}
	}
	if protectedRouter {
		return nil
	}
	return nested
}

func factoryCookieScope(childRouter *ast.Node, context *model.SecurityRuleContext) bool {
	routers := factoryRouterScopes.InProgram(context.Program, func() map[*ast.Node]bool {
		factories := jskit.NewSet[*ast.Node]()
		routerIndex := parentMountIndex(context)
		callsByFile := map[*ast.SourceFile]map[*ast.Node][]*ast.Node{}
		for _, router := range routerIndex.Keys() {
			mounts, _ := routerIndex.Get(router)
			// A provider's path may vary. Only middleware that covers every path under the parent
			// can establish cookie scope, and any overlapping protection keeps that scope uncertain.
			covered := slices.ContainsFunc(mounts, func(entry parentMount) bool {
				if entry.application.unorderedProtection {
					return false
				}
				active := entry.application.middleware[:entry.preceding]
				return slices.ContainsFunc(active, func(candidate mount) bool {
					return candidate.kind == coreproject.MiddlewareKindCookie && matchesPrefix(entry.prefix, candidate.prefix)
				}) &&
					!slices.ContainsFunc(active, func(candidate mount) bool {
						return candidate.kind != coreproject.MiddlewareKindCookie &&
							(!plainPath.Test(candidate.prefix) ||
								matchesPrefix(jskit.ToLowerCase(entry.prefix), jskit.ToLowerCase(candidate.prefix)) ||
								matchesPrefix(jskit.ToLowerCase(candidate.prefix), jskit.ToLowerCase(entry.prefix)))
					})
			})
			if !covered {
				continue
			}
			routerFile := ast.GetSourceFileOfNode(router)
			if callsByFile[routerFile] == nil {
				callsByFile[routerFile] = routerCallsInFile(routerFile, context)
			}
			for _, child := range unprotectedRouterFactories(router, callsByFile[routerFile][router], context) {
				factories.Add(child)
			}
		}
		scopedRouters := map[*ast.Node]bool{}
		for _, factory := range factories.Values() {
			child := securitybindingsexpress.ReturnedRouter(factory, context.Checker)
			if child == nil || factory.Body() == nil {
				continue
			}
			if !factoryRouterProtected(factory, child, context) {
				scopedRouters[child] = true
			}
		}
		return scopedRouters
	})
	return routers[childRouter]
}

func parentCookieScope(router *ast.Node, route string, method string, context *model.SecurityRuleContext) bool {
	if !plainPath.Test(route) {
		return false
	}
	exported := slices.ContainsFunc(tsx.Statements(ast.GetSourceFileOfNode(router).AsNode()), func(statement *ast.Node) bool {
		if !ast.IsExportAssignment(statement) || statement.AsExportAssignment().IsExportEquals {
			return false
		}
		expression := expressionOf(statement)
		return ast.IsIdentifier(expression) && secmisc.ConstantDeclaration(expression, context.Checker) == router
	})
	if !exported {
		body := router.Parent.Parent.Parent
		return ast.IsBlock(body) && ast.IsFunctionDeclaration(tsx.Parent(body)) && factoryCookieScope(router, context)
	}
	mounts, _ := parentMountIndex(context).Get(router)
	return slices.ContainsFunc(mounts, func(entry parentMount) bool {
		if entry.application.unorderedProtection {
			return false
		}
		fullPath := trimTrailingSlash(entry.prefix) + route
		cookie := false
		for index := 0; index < entry.preceding; index++ {
			candidate := entry.application.middleware[index]
			if candidate.csrf != nil && !coreproject.CoversMethod(*candidate.csrf, method) {
				continue
			}
			if candidate.kind == coreproject.MiddlewareKindCookie {
				cookie = cookie || matchesPrefix(fullPath, candidate.prefix)
			} else if !plainPath.Test(candidate.prefix) ||
				(candidate.exact && jskit.ToLowerCase(fullPath) == jskit.ToLowerCase(candidate.prefix)) ||
				(!candidate.exact && matchesPrefix(jskit.ToLowerCase(fullPath), jskit.ToLowerCase(candidate.prefix))) {
				return false
			}
		}
		return cookie
	})
}

func isRouterCsrfProtection(value *ast.Node, router *ast.Node, context *model.SecurityRuleContext) bool {
	hook := sharedmisc.UnwrapExpression(value)
	return ast.IsPropertyAccessExpression(hook) &&
		hook.Name().Text() == "csrfProtection" &&
		ast.IsIdentifier(expressionOf(hook)) &&
		secmisc.ConstantDeclaration(expressionOf(hook), context.Checker) == router
}

func mountedMiddleware(call *ast.Node, method string, router *ast.Node, context *model.SecurityRuleContext) []mount {
	first := argumentAt(call, 0)
	if first == nil {
		return nil
	}
	if method == "addHook" {
		hook := argumentAt(call, 1)
		hookName := ""
		if ast.IsStringLiteralLike(first) {
			hookName = first.Text()
		}
		if hook != nil && (hookName == "onRequest" || hookName == "preHandler") && isRouterCsrfProtection(hook, router, context) {
			return []mount{{prefix: "/", kind: coreproject.MiddlewareKindCsrf}}
		}
		return nil
	}
	if method == "register" {
		return registeredFastifyMiddleware(first, argumentAt(call, 1), context)
	}
	return expressUseMounts(astkit.Arguments(call), first, context)
}

func registeredFastifyMiddleware(plugin *ast.Node, options *ast.Node, context *model.SecurityRuleContext) []mount {
	module := moduleOf(securitybindings.ImportedFrom(plugin, context.Checker))
	if module == "@fastify/csrf-protection" || module == "fastify-csrf" {
		return []mount{{prefix: "/", kind: mountKindCsrfPlugin}}
	}
	if module != "@fastify/session" && module != "@fastify/cookie" {
		return nil
	}
	kind := coreproject.MiddlewareKindCookie
	if module == "@fastify/session" && coreproject.StrictCookie(options, module) {
		kind = coreproject.MiddlewareKindStrict
	}
	return []mount{{prefix: "/", kind: kind, lax: module == "@fastify/session" && coreproject.LaxCookie(options, module)}}
}

func expressUseMounts(args []*ast.Node, first *ast.Node, context *model.SecurityRuleContext) []mount {
	firstValue := sharedmisc.UnwrapExpression(first)
	scoped := ast.IsStringLiteralLike(firstValue)
	prefix := "/"
	skipped := 0
	if scoped {
		prefix = mountPrefixOf(firstValue.Text())
		skipped = 1
	}
	middleware := slices.Collect(coreproject.ReachableMiddleware(args[min(skipped, len(args)):]))
	verdicts := make([]coreproject.MiddlewareVerdictValue, len(middleware))
	for index, argument := range middleware {
		verdicts[index] = coreproject.MiddlewareVerdict(argument, context, 0)
	}
	var initial *coreproject.MiddlewareVerdictValue
	if len(verdicts) > 0 {
		initial = &verdicts[0]
	}
	// Only a known handler distinguishes a pathless multi-argument mount from an unresolved scope.
	_, initialIsCsrf := coreproject.CsrfVerdict(initial)
	pathUnknown := !scoped &&
		len(args) > 1 &&
		(initial == nil || (initial.Kind != coreproject.MiddlewareVerdictCookie && initial.Kind != coreproject.MiddlewareVerdictStrict)) &&
		!initialIsCsrf &&
		!(len(middleware) > 0 && len(context.Checker.GetCallSignatures(context.Checker.GetTypeAtLocation(middleware[0]))) > 0)
	mounts := []mount{}
	for index, verdict := range verdicts {
		if coverage, isCsrf := coreproject.CsrfVerdict(&verdict); isCsrf {
			kind := coreproject.MiddlewareKindCsrf
			if pathUnknown {
				kind = mountKindCustom
			}
			mounts = append(mounts, mount{prefix: prefix, kind: kind, csrf: &coverage, unknownScope: pathUnknown})
		} else if verdict.Kind == coreproject.MiddlewareVerdictCustom {
			mounts = append(mounts, mount{prefix: prefix, kind: mountKindCustom, unknownScope: pathUnknown})
		} else if !pathUnknown && (verdict.Kind == coreproject.MiddlewareVerdictCookie || verdict.Kind == coreproject.MiddlewareVerdictStrict) {
			kind := coreproject.MiddlewareKindCookie
			if verdict.Kind == coreproject.MiddlewareVerdictStrict {
				kind = coreproject.MiddlewareKindStrict
			}
			mounts = append(mounts, mount{
				prefix: prefix,
				kind:   kind,
				lax:    verdict.Kind == coreproject.MiddlewareVerdictCookie && coreproject.LaxSessionMiddleware(middleware[index], context),
			})
		}
	}
	return mounts
}

func fastifyHook(call *ast.Node, router *ast.Node, context *model.SecurityRuleContext) bool {
	options := argumentAt(call, 1)
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return false
	}
	return slices.ContainsFunc([]string{"onRequest", "preHandler"}, func(key string) bool {
		hook := coreproject.OwnValue(options, key)
		var hooks []*ast.Node
		if hook != nil && ast.IsArrayLiteralExpression(hook) {
			hooks = hook.Elements()
		} else if hook != nil {
			hooks = []*ast.Node{hook}
		}
		return slices.ContainsFunc(hooks, func(candidate *ast.Node) bool {
			return isRouterCsrfProtection(candidate, router, context)
		})
	})
}

var cookieJars = map[string]bool{"cookies": true, "signedCookies": true}

func readsCookieJar(handler *ast.Node) bool {
	reads := false
	if handler != nil {
		relmisc.WalkNodes(handler, func(node *ast.Node) bool {
			if ast.IsPropertyAccessExpression(node) && cookieJars[node.Name().Text()] {
				reads = true
			}
			return reads
		}, nil)
	}
	return reads
}

// protection is what routeProtection returns.
type protection struct {
	customMiddleware bool
	uncertainScope   bool
	kinds            map[coreproject.MiddlewareKind]bool
	laxSession       bool
}

func routeProtection(call *ast.Node, method string, applicable []mount, context *model.SecurityRuleContext) protection {
	// Project middleware keeps a route contextual, as before cross-file mounts were followed, without
	// changing what the recognized middleware in the same file proves.
	customMiddleware := slices.ContainsFunc(applicable, func(entry mount) bool { return entry.kind == mountKindCustom })
	uncertainScope := slices.ContainsFunc(applicable, func(entry mount) bool { return entry.unknownScope })
	kinds := map[coreproject.MiddlewareKind]bool{}
	for _, entry := range applicable {
		if entry.kind != mountKindCustom {
			kinds[entry.kind] = true
		}
	}
	laxSources, otherSources := 0, 0
	for _, entry := range applicable {
		if entry.kind == coreproject.MiddlewareKindCookie {
			if entry.lax {
				laxSources++
			} else {
				otherSources++
			}
		}
	}
	arguments := astkit.Arguments(call)
	for _, argument := range arguments[min(1, len(arguments)):] {
		argumentKinds := coreproject.MiddlewareKinds(argument, context, method)
		if slices.Contains(argumentKinds, coreproject.MiddlewareKindCookie) {
			if coreproject.LaxSessionMiddleware(argument, context) {
				laxSources++
			} else {
				otherSources++
			}
		}
		for _, kind := range argumentKinds {
			kinds[kind] = true
		}
		if coreproject.EndsChain(argument) {
			break
		}
	}
	// Another cookie the route relies on may have no SameSite protection, so every cookie source must be Lax.
	laxSession := laxSources > 0 && otherSources == 0
	return protection{customMiddleware: customMiddleware, uncertainScope: uncertainScope, kinds: kinds, laxSession: laxSession}
}

func isCsrfProtected(kinds map[coreproject.MiddlewareKind]bool, call *ast.Node, app *ast.Node, context *model.SecurityRuleContext) bool {
	return kinds[coreproject.MiddlewareKindCsrf] ||
		(kinds[coreproject.MiddlewareKindStrict] && !kinds[coreproject.MiddlewareKindCookie]) ||
		(kinds[mountKindCsrfPlugin] && fastifyHook(call, app, context))
}

func checkRegistration(call *ast.Node, apps map[*ast.Node][]mount, context *model.SecurityRuleContext) {
	if !ast.IsPropertyAccessExpression(expressionOf(call)) {
		return
	}
	method := expressionOf(call).Name().Text()
	isMount := method == "use" || method == "register" || method == "addHook"
	if !isMount && !routes[method] {
		return
	}
	app := routerBinding(call, context)
	if app == nil {
		return
	}
	existing := apps[app]
	if isMount {
		existing = append(existing, mountedMiddleware(call, method, app, context)...)
		apps[app] = existing
		return
	}
	path := argumentAt(call, 0)
	if path == nil || !ast.IsStringLiteralLike(path) {
		return
	}
	applicable := []mount{}
	for _, entry := range existing {
		if (entry.csrf == nil || coreproject.CoversMethod(*entry.csrf, method)) && matchesPrefix(path.Text(), entry.prefix) {
			applicable = append(applicable, entry)
		}
	}
	routeProtected := routeProtection(call, method, applicable, context)
	kinds := routeProtected.kinds
	if isCsrfProtected(kinds, call, app, context) {
		return
	}
	arguments := astkit.Arguments(call)
	handlerArgument := lastOf(arguments)
	handlers := arguments[min(1, len(arguments)):]
	// A handler that still reads the cookie jar uses a cookie credential whatever passport does.
	stateless := !readsCookieJar(handlerArgument) &&
		slices.ContainsFunc(handlers, func(argument *ast.Node) bool { return coreproject.StatelessPassport(argument, context) })
	if slices.ContainsFunc(handlers, func(argument *ast.Node) bool {
		return coreproject.ConsumesCookieCredential(argument, context.Checker)
	}) || (kinds[coreproject.MiddlewareKindCookie] && !stateless && coreproject.GuardsOnCookieIdentity(handlerArgument, context.Checker)) {
		mayBeVerifiedElsewhere := routeProtected.uncertainScope ||
			(!kinds[coreproject.MiddlewareKindCookie] &&
				(routeProtected.customMiddleware || !ast.IsVariableDeclaration(app) || !parentCookieScope(app, path.Text(), method, context)))
		// A router with no recognized mount may be protected by the app that mounts it. A default finding also
		// needs the cookie middleware modeled, on this route, its app or a parent app.
		reason := ""
		if routeProtected.laxSession {
			reason = coreproject.LaxReason
		} else if mayBeVerifiedElsewhere {
			reason = "A parent app, gateway or custom middleware may verify requests before this route."
		}
		context.Report(
			call,
			"express-cookie-auth-missing-csrf",
			"This state-changing route can use an incoming cookie credential or session identity. Check for CSRF protection before the handler changes state.",
			reason,
			nil,
		)
		return
	}
	if !kinds[coreproject.MiddlewareKindCookie] || stateless {
		return
	}
	reason := "A gateway, custom middleware or another module may verify requests before this route."
	if routeProtected.laxSession {
		reason = coreproject.LaxReason
	}
	context.Report(
		call,
		"express-cookie-auth-missing-csrf",
		"This state-changing route has cookie middleware with no recognized CSRF check. Confirm that authentication uses these cookies and that requests are verified.",
		reason,
		nil,
	)
}

func CheckExpressCookieAuthCsrf(sourceFile *ast.SourceFile, context *model.SecurityRuleContext) {
	// Only a previous registration in the same block establishes a known middleware chain.
	var visit func(scope *ast.Node)
	visit = func(scope *ast.Node) {
		if ast.IsSourceFile(scope) || ast.IsBlock(scope) {
			apps := map[*ast.Node][]mount{}
			for _, statement := range tsx.Statements(scope) {
				if !ast.IsExpressionStatement(statement) {
					continue
				}
				expression := sharedmisc.UnwrapExpression(expressionOf(statement))
				call := expression
				if ast.IsAwaitExpression(expression) {
					call = sharedmisc.UnwrapExpression(expressionOf(expression))
				}
				if ast.IsCallExpression(call) {
					checkRegistration(call, apps, context)
				}
			}
		}
		tsx.ForEachChild(scope, visit)
	}
	visit(sourceFile.AsNode())
}
