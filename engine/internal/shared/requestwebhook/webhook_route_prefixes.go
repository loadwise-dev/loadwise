package requestwebhook

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coreuncaught"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestframework"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var expressPackages = []string{"express", "@types/express", "@types/express-serve-static-core"}
var adonisPackages = []string{"@adonisjs/http-server"}

// routePackages is the TypeScript list built from the Express and Adonis lists; it is built once and never written.
var routePackages = append(append(append([]string{}, expressPackages...), adonisPackages...),
	"fastify",
	"hono",
	"@koa/router",
	"koa-router",
	"@types/koa-router",
	"@types/koa__router",
)
var webhookSegment = jsre.MustCompile(`webhook`, "i")

// referenceDeclaration returns nil where the TypeScript returns undefined.
func referenceDeclaration(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := perfanalysis.ResolvedSymbol(sharedmisc.UnwrapExpression(node), typeChecker)
	if symbol == nil {
		return nil
	}
	if symbol.ValueDeclaration != nil {
		return symbol.ValueDeclaration
	}
	if len(symbol.Declarations) > 0 {
		return symbol.Declarations[0]
	}
	return nil
}

// chainedPrefix returns ok false where the TypeScript returns undefined. fileSystem is added for DeclaredInPackage.
func chainedPrefix(fileSystem vfs.FS, group *ast.Node, typeChecker *checker.Checker) (string, bool) {
	current := group
	prefix := ""
	hasPrefix := false
	for {
		member := tsx.Parent(current)
		if member == nil || !ast.IsPropertyAccessExpression(member) || tsx.Unreparse(member.Expression()) != current {
			return prefix, hasPrefix
		}
		outer := requestframework.MemberCall(tsx.Parent(member))
		if outer == nil || outer.Callee != member {
			return prefix, hasPrefix
		}
		if member.Name().Text() == "prefix" {
			if !perfanalysis.DeclaredInPackage(fileSystem, member, typeChecker, adonisPackages) {
				return "", false
			}
			next, ok := perfanalysis.StringValue(astkit.RawArgument(outer.Call, 0))
			if !ok {
				return "", false
			}
			// Adonis prepends each subsequent prefix to the path already built by the group.
			prefix = requestframework.JoinPaths(next, prefix)
			hasPrefix = true
		}
		current = outer.Call
	}
}

// adonisRouterIdentity returns nil where the TypeScript returns undefined.
func adonisRouterIdentity(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	current := sharedmisc.UnwrapExpression(node)
	for hop := 0; hop < 5; hop++ {
		declaration := referenceDeclaration(current, typeChecker)
		if declaration == nil || !ast.IsVariableDeclaration(declaration) {
			return declaration
		}
		if tsx.Parent(declaration).Flags&ast.NodeFlagsConst == 0 && !ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
			return nil
		}
		if declaration.Initializer() == nil {
			return declaration
		}
		value := sharedmisc.UnwrapExpression(declaration.Initializer())
		if !ast.IsIdentifier(value) && !ast.IsPropertyAccessExpression(value) {
			return declaration
		}
		current = value
	}
	tail := referenceDeclaration(current, typeChecker)
	if tail != nil &&
		ast.IsVariableDeclaration(tail) &&
		tsx.Parent(tail).Flags&ast.NodeFlagsConst == 0 &&
		!ast.GetSourceFileOfNode(tail).IsDeclarationFile {
		return nil
	}
	return tail
}

// Only direct group callbacks on the same Adonis router contribute URL prefixes. An ordinary
// callback can run after group registration, so its body does not inherit the group. fileSystem is added for
// DeclaredInPackage.
func adonisGroupedPath(fileSystem vfs.FS, call *ast.Node, receiver *ast.Node, path string, typeChecker *checker.Checker) string {
	router := adonisRouterIdentity(receiver, typeChecker)
	if router == nil {
		return path
	}
	for node := tsx.Parent(call); node != nil; node = tsx.Parent(node) {
		if !ast.IsFunctionLike(node) {
			continue
		}
		group := requestframework.MemberCall(tsx.Parent(node))
		if group == nil ||
			tsx.Unreparse(astkit.RawArgument(group.Call, 0)) != node ||
			group.Callee.Name().Text() != "group" ||
			!perfanalysis.DeclaredInPackage(fileSystem, group.Callee, typeChecker, adonisPackages) ||
			adonisRouterIdentity(group.Callee.Expression(), typeChecker) != router {
			break
		}
		if prefix, ok := chainedPrefix(fileSystem, group.Call, typeChecker); ok {
			path = requestframework.JoinPaths(prefix, path)
		}
	}
	return path
}

// expressRouter returns nil where the TypeScript returns undefined.
func expressRouter(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	initializer := perfanalysis.InitializerOf(sharedmisc.UnwrapExpression(expression), typeChecker)
	if initializer == nil || !ast.IsCallExpression(initializer) {
		return nil
	}
	callee := sharedmisc.UnwrapExpression(initializer.Expression())
	direct := securitybindings.ImportedFrom(callee, typeChecker)
	if direct != nil && direct.Module == "express" && direct.Exported != nil && *direct.Exported == "Router" {
		return initializer
	}
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "Router" {
		return nil
	}
	receiver := securitybindings.ImportedFrom(callee.Expression(), typeChecker)
	if receiver != nil && receiver.Module == "express" && receiver.Exported != nil &&
		(*receiver.Exported == "default" || *receiver.Exported == "*") {
		return initializer
	}
	return nil
}

// literalItems is the TypeScript generator, run to completion: nested array literals are flattened in order and a
// spread element is skipped.
func literalItems(expressions []*ast.Node) []*ast.Node {
	pending := make([]*ast.Node, 0, len(expressions))
	for index := len(expressions) - 1; index >= 0; index-- {
		pending = append(pending, expressions[index])
	}
	items := []*ast.Node{}
	for len(pending) > 0 {
		element := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		value := sharedmisc.UnwrapExpression(element)
		if ast.IsArrayLiteralExpression(value) {
			elements := value.Elements()
			for index := len(elements) - 1; index >= 0; index-- {
				pending = append(pending, elements[index])
			}
		} else if !ast.IsSpreadElement(value) {
			items = append(items, value)
		}
	}
	return items
}

func statementInitializers(statement *ast.Node) []*ast.Node {
	if ast.IsExpressionStatement(statement) {
		return []*ast.Node{statement.Expression()}
	}
	if !ast.IsVariableStatement(statement) {
		return []*ast.Node{}
	}
	initializers := []*ast.Node{}
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		if declaration.Initializer() != nil {
			initializers = append(initializers, declaration.Initializer())
		}
	}
	return initializers
}

type mountedRoute struct {
	call         *ast.Node
	path         string
	callbackArgs []*ast.Node
}

// expressRoutesBySource is the TypeScript WeakMap<SourceFile, WeakMap<CheckerAdapter, Map<CallExpression,
// MountedRoute[]>>>: the checker keys the program-level state, the source file the first map.
var expressRoutesBySource = rule.NewKey[map[*ast.SourceFile]map[*ast.Node][]mountedRoute]("requestwebhook.expressRoutesBySource")

// expressRoutes has a leading fileSystem parameter: DeclaredInPackage reads the file system.
func expressRoutes(fileSystem vfs.FS, source *ast.SourceFile, typeChecker *checker.Checker) map[*ast.Node][]mountedRoute {
	bySource := expressRoutesBySource.InChecker(typeChecker, func() map[*ast.SourceFile]map[*ast.Node][]mountedRoute {
		return map[*ast.SourceFile]map[*ast.Node][]mountedRoute{}
	})
	if cached, found := bySource[source]; found {
		return cached
	}
	routes := map[*ast.Node][]mountedRoute{}
	for _, statement := range tsx.Statements(source.AsNode()) {
		for _, initializer := range statementInitializers(statement) {
			recordPostRoute(fileSystem, initializer, typeChecker, routes)
		}
	}
	bySource[source] = routes
	return routes
}

// recordPostRoute adds the paths of an Express `post` registration to the routes of its router.
func recordPostRoute(fileSystem vfs.FS, initializer *ast.Node, typeChecker *checker.Checker, routes map[*ast.Node][]mountedRoute) {
	registration := requestframework.MemberCall(sharedmisc.UnwrapExpression(initializer))
	if registration == nil || registration.Callee.Name().Text() != "post" {
		return
	}
	if !perfanalysis.DeclaredInPackage(fileSystem, registration.Callee, typeChecker, expressPackages) {
		return
	}
	router := expressRouter(registration.Callee.Expression(), typeChecker)
	pathArgument := astkit.RawArgument(registration.Call, 0)
	registrationArguments := tsx.Arguments(registration.Call)
	var callbackArgs []*ast.Node
	if len(registrationArguments) > 1 {
		callbackArgs = registrationArguments[1:]
	}
	if router == nil {
		routeCall := requestframework.MemberCall(sharedmisc.UnwrapExpression(registration.Callee.Expression()))
		if routeCall == nil ||
			routeCall.Callee.Name().Text() != "route" ||
			!perfanalysis.DeclaredInPackage(fileSystem, routeCall.Callee, typeChecker, expressPackages) {
			return
		}
		router = expressRouter(routeCall.Callee.Expression(), typeChecker)
		pathArgument = astkit.RawArgument(routeCall.Call, 0)
		callbackArgs = registrationArguments
	}
	if router == nil || pathArgument == nil {
		return
	}
	mounted := routes[router]
	for _, pathArgumentPart := range literalItems([]*ast.Node{pathArgument}) {
		if path, ok := perfanalysis.StringValue(pathArgumentPart); ok {
			mounted = append(mounted, mountedRoute{call: registration.Call, path: path, callbackArgs: callbackArgs})
		}
	}
	routes[router] = mounted
}

func mountedRouterRoutes(fileSystem vfs.FS, router *ast.Node, prefixes []string, typeChecker *checker.Checker) []mountedRoute {
	routerRoutes := expressRoutes(fileSystem, ast.GetSourceFileOfNode(router), typeChecker)[router]
	// A route whose own path already names a webhook is reported as a direct registration. Every other
	// path of the same call still gains the mounted prefix, so keep it here.
	nonDirect := []mountedRoute{}
	for _, route := range routerRoutes {
		if !webhookSegment.Test(route.path) {
			nonDirect = append(nonDirect, route)
		}
	}
	mounted := []mountedRoute{}
	for _, prefix := range prefixes {
		for _, route := range nonDirect {
			mounted = append(mounted, mountedRoute{
				call:         route.call,
				callbackArgs: route.callbackArgs,
				path:         requestframework.JoinPaths(prefix, route.path),
			})
		}
	}
	return mounted
}

// Report at the mount. This keeps a cross-file finding with the source that supplies the prefix
// and depends on the imported router, so removing the prefix invalidates the right scan entry.
func expressMountedRoutes(fileSystem vfs.FS, call *ast.Node, typeChecker *checker.Checker) []mountedRoute {
	mount := requestframework.MemberCall(call)
	callArguments := tsx.Arguments(call)
	if mount == nil || mount.Callee.Name().Text() != "use" || len(callArguments) < 2 {
		return []mountedRoute{}
	}
	if !perfanalysis.DeclaredInPackage(fileSystem, mount.Callee, typeChecker, expressPackages) {
		return []mountedRoute{}
	}
	prefixes := []string{}
	for _, prefixPart := range literalItems([]*ast.Node{callArguments[0]}) {
		if prefix, ok := perfanalysis.StringValue(prefixPart); ok && webhookSegment.Test(prefix) {
			prefixes = append(prefixes, prefix)
		}
	}
	if len(prefixes) == 0 {
		return []mountedRoute{}
	}
	routes := []mountedRoute{}
	for _, argument := range literalItems(callArguments[1:]) {
		if router := expressRouter(argument, typeChecker); router != nil {
			routes = append(routes, mountedRouterRoutes(fileSystem, router, prefixes, typeChecker)...)
		}
	}
	return routes
}

type webhookRegistration struct {
	handler model.FunctionWithBody
	route   string
}

// The chained `router.route('/webhooks')` call a `.post(...)` registration continues, when the
// registration is a chained route rather than a direct `.post(path, ...)` call. Returns nil where the TypeScript
// returns undefined; fileSystem is added for DeclaredInPackage.
func chainedRoutePath(fileSystem vfs.FS, call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	registration := requestframework.MemberCall(call)
	if registration == nil {
		return nil
	}
	routeCall := requestframework.MemberCall(sharedmisc.UnwrapExpression(registration.Callee.Expression()))
	if routeCall == nil || routeCall.Callee.Name().Text() != "route" {
		return nil
	}
	if !perfanalysis.DeclaredInPackage(fileSystem, routeCall.Callee, typeChecker, expressPackages) {
		return nil
	}
	return astkit.RawArgument(routeCall.Call, 0)
}

// webhookHandler returns nil where the TypeScript returns undefined.
func webhookHandler(typeChecker *checker.Checker, callbackArgs []*ast.Node) model.FunctionWithBody {
	if len(callbackArgs) == 0 {
		return nil
	}
	lastArg := sharedmisc.UnwrapExpression(callbackArgs[len(callbackArgs)-1])
	if action := coreuncaught.ControllerAction(lastArg, typeChecker); action != nil {
		return action
	}
	items := literalItems(callbackArgs)
	var last *ast.Node
	if len(items) > 0 {
		last = items[len(items)-1]
	}
	if coresyntaxast.IsFunctionWithBody(last) {
		return last
	}
	return nil
}

type directWebhookResult struct {
	webhookRegistration
	callbackArgs []*ast.Node
}

// directWebhook returns nil where the TypeScript returns undefined; fileSystem is added for DeclaredInPackage.
func directWebhook(fileSystem vfs.FS, call *ast.Node, typeChecker *checker.Checker) *directWebhookResult {
	registration := requestframework.MemberCall(call)
	if registration == nil || !perfanalysis.DeclaredInPackage(fileSystem, registration.Callee, typeChecker, routePackages) {
		return nil
	}
	// A chained `router.route('/path').post(...)` call reads its path from the `.route(...)` call: the
	// `.post(...)` argument is the handler, not a path.
	chained := chainedRoutePath(fileSystem, call, typeChecker)
	pathArg := chained
	if pathArg == nil {
		pathArg = astkit.RawArgument(call, 0)
	}
	if pathArg == nil {
		return nil
	}
	callArguments := tsx.Arguments(call)
	var callbackArgs []*ast.Node
	if chained == nil {
		if len(callArguments) > 1 {
			callbackArgs = callArguments[1:]
		}
	} else {
		callbackArgs = callArguments
	}
	for _, pathPart := range literalItems([]*ast.Node{pathArg}) {
		path, ok := perfanalysis.StringValue(pathPart)
		if !ok {
			continue
		}
		route := adonisGroupedPath(fileSystem, call, registration.Callee.Expression(), path, typeChecker)
		if !webhookSegment.Test(route) {
			continue
		}
		if handler := webhookHandler(typeChecker, callbackArgs); handler != nil {
			return &directWebhookResult{webhookRegistration: webhookRegistration{handler: handler, route: route}, callbackArgs: callbackArgs}
		}
	}
	return nil
}

func identifierBindingSymbol(node *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	parent := tsx.Parent(node)
	if ast.IsShorthandPropertyAssignment(parent) && parent.Name() == node {
		return typeChecker.GetShorthandAssignmentValueSymbol(parent)
	}
	return typeChecker.GetSymbolAtLocation(node)
}

// indexOfStatement is `statements.indexOf(statement)`.
func indexOfStatement(statements []*ast.Node, statement *ast.Node) int {
	for index, candidate := range statements {
		if candidate == statement {
			return index
		}
	}
	return -1
}

// Avoid following a declaration across a possible mutation or escape before registration.
func unchangedBindingBefore(identifier *ast.Node, declaration *ast.Node, selection *ast.Node, typeChecker *checker.Checker) bool {
	source := ast.GetSourceFileOfNode(selection)
	if tsx.Parent(declaration) != source.AsNode() {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil {
		return false
	}
	registration := tsx.FindAncestor(selection, func(node *ast.Node) bool {
		return tsx.Parent(node) == source.AsNode() && ast.IsStatement(node)
	})
	if registration == nil {
		return false
	}
	statements := tsx.Statements(source.AsNode())
	start := indexOfStatement(statements, declaration)
	finish := indexOfStatement(statements, registration)
	if start < 0 || finish < 0 {
		return false
	}
	precedingStart := start + 1
	if ast.IsFunctionDeclaration(declaration) {
		precedingStart = 0
	}
	if finish < precedingStart {
		return false
	}
	position := tsx.Start(source, selection)
	var references func(node *ast.Node, checkPosition bool) bool
	references = func(node *ast.Node, checkPosition bool) bool {
		if ast.IsExportDeclaration(node) {
			return false
		}
		if ast.IsIdentifier(node) &&
			node.Text() == identifier.Text() &&
			(!checkPosition || tsx.Start(source, node) < position) &&
			identifierBindingSymbol(node, typeChecker) == symbol {
			return true
		}
		return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return references(child, checkPosition) })
	}
	for _, statement := range statements[precedingStart : finish+1] {
		if statement != declaration && references(statement, true) {
			return false
		}
	}
	for _, statement := range statements {
		if statement != declaration && ast.IsFunctionDeclaration(statement) && references(statement, false) {
			return false
		}
	}
	return true
}

// unchangedExpressCallback returns nil where the TypeScript returns undefined.
func unchangedExpressCallback(access *ast.Node, typeChecker *checker.Checker) model.FunctionWithBody {
	receiver := sharedmisc.UnwrapExpression(access.Expression())
	if !ast.IsIdentifier(receiver) {
		return nil
	}
	object := sharedmisc.ConstInitializer(receiver, typeChecker)
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	var binding *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(receiver); symbol != nil {
		binding = symbol.ValueDeclaration
	}
	if binding == nil || !ast.IsVariableDeclaration(binding) {
		return nil
	}
	list := tsx.Parent(binding)
	if !ast.IsVariableDeclarationList(list) || len(list.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return nil
	}
	statement := tsx.Parent(list)
	if !ast.IsVariableStatement(statement) || !unchangedBindingBefore(receiver, statement, access, typeChecker) {
		return nil
	}
	property, unknown := coresyntaxast.EffectiveProperty(object, access.Name().Text(), &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil || unknown {
		return nil
	}
	if ast.IsGetAccessorDeclaration(property) || ast.IsSetAccessorDeclaration(property) {
		return nil
	}
	handler := property
	if ast.IsPropertyAssignment(property) {
		handler = sharedmisc.UnwrapExpression(property.Initializer())
	}
	if coresyntaxast.IsFunctionWithBody(handler) {
		return handler
	}
	return nil
}

func isUnchangedCrossFileFunction(value *ast.Node, handler *ast.Node, typeChecker *checker.Checker) bool {
	source := ast.GetSourceFileOfNode(handler)
	if tsx.Parent(handler) != source.AsNode() {
		return false
	}
	if handler.Name() == nil {
		return true
	}
	symbol := perfanalysis.ResolvedSymbol(value, typeChecker)
	if symbol == nil {
		return false
	}
	name := handler.Name().Text()
	var references func(node *ast.Node) bool
	references = func(node *ast.Node) bool {
		if ast.IsExportDeclaration(node) {
			return false
		}
		if ast.IsIdentifier(node) && node.Text() == name && identifierBindingSymbol(node, typeChecker) == symbol {
			return true
		}
		return tsx.ForEachChildUntil(node, references)
	}
	for _, statement := range tsx.Statements(source.AsNode()) {
		if statement != handler && references(statement) {
			return false
		}
	}
	return true
}

func effectiveArity(handler model.FunctionWithBody) int {
	arity := 0
	for _, parameter := range tsx.Parameters(handler) {
		if parameter.AsParameterDeclaration().DotDotDotToken != nil || parameter.Initializer() != nil {
			break
		}
		if ast.IsIdentifier(parameter.Name()) && parameter.Name().Text() == "this" {
			continue
		}
		arity++
	}
	return arity
}

func expressCallbacksForArguments(argumentsList []*ast.Node, typeChecker *checker.Checker) []model.FunctionWithBody {
	callbacks := []model.FunctionWithBody{}
	push := func(handler model.FunctionWithBody) {
		if handler != nil && effectiveArity(handler) <= 3 {
			callbacks = append(callbacks, handler)
		}
	}
	for _, value := range literalItems(argumentsList) {
		if coresyntaxast.IsFunctionWithBody(value) {
			push(value)
			continue
		}
		if ast.IsPropertyAccessExpression(value) {
			push(unchangedExpressCallback(value, typeChecker))
			continue
		}
		if !ast.IsIdentifier(value) {
			continue
		}
		handler := referenceDeclaration(value, typeChecker)
		if coresyntaxast.IsFunctionWithBody(handler) {
			if referencesUnchangedHandler(value, handler, typeChecker) {
				push(handler)
			}
			continue
		}
		if initializer := perfanalysis.InitializerOf(value, typeChecker); coresyntaxast.IsFunctionWithBody(initializer) {
			push(initializer)
		}
	}
	return callbacks
}

// referencesUnchangedHandler reports whether a reference to a function declaration still names the declared function.
func referencesUnchangedHandler(value *ast.Node, handler *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsFunctionDeclaration(handler) {
		return true
	}
	if ast.GetSourceFileOfNode(handler) == ast.GetSourceFileOfNode(value) {
		return unchangedBindingBefore(value, handler, value, typeChecker)
	}
	return isUnchangedCrossFileFunction(value, handler, typeChecker)
}

// A callback reaches the chain only when earlier middleware calls `next()`. An Express middleware
// that cannot receive `next` (at most two parameters, no rest or default parameter) cannot pass the
// request on, so the callbacks after it never run.
func cannotContinueRoute(handler model.FunctionWithBody) bool {
	for _, parameter := range tsx.Parameters(handler) {
		if parameter.AsParameterDeclaration().DotDotDotToken != nil || parameter.Initializer() != nil {
			return false
		}
	}
	return effectiveArity(handler) <= 2
}

// Only the callbacks Express can reach run: a callback that cannot receive `next` ends the chain, so
// the callbacks packed after it (directly or in an array) never run. A recognized guard also stops
// the search, because an insert after it is already guarded. hasIdempotencyGuard is nil where the TypeScript omits it.
func expressCallbacks(callbackArgs []*ast.Node, typeChecker *checker.Checker, hasIdempotencyGuard func(handler model.FunctionWithBody) bool) []model.FunctionWithBody {
	callbacks := expressCallbacksForArguments(callbackArgs, typeChecker)
	reachable := callbacks
	for index, callback := range callbacks {
		if cannotContinueRoute(callback) {
			reachable = callbacks[:index+1]
			break
		}
	}
	if hasIdempotencyGuard == nil {
		return reachable
	}
	for index, callback := range reachable {
		if hasIdempotencyGuard(callback) {
			return reachable[:index+1]
		}
	}
	return reachable
}

// mountedWebhooks has a leading fileSystem parameter: expressMountedRoutes reads the file system.
func mountedWebhooks(fileSystem vfs.FS, call *ast.Node, method string, typeChecker *checker.Checker, hasIdempotencyGuard func(handler model.FunctionWithBody) bool) []webhookRegistration {
	registrations := []webhookRegistration{}
	if method == "use" {
		for _, mounted := range expressMountedRoutes(fileSystem, call, typeChecker) {
			for _, handler := range expressCallbacks(mounted.callbackArgs, typeChecker, hasIdempotencyGuard) {
				registrations = append(registrations, webhookRegistration{handler: handler, route: mounted.path})
			}
		}
		return registrations
	}
	if method == "register" {
		for _, mounted := range requestframework.NestMountedControllers(call, typeChecker) {
			for _, webhook := range coreuncaught.MountedNestWebhooks(mounted.Controller, mounted.Prefix, typeChecker) {
				registrations = append(registrations, webhookRegistration{handler: webhook.Handler, route: webhook.Route})
			}
		}
		return registrations
	}
	return registrations
}

func checkPostWebhook(
	call *ast.Node,
	context *model.PerformanceRuleContext,
	findUnguardedInsert func(handler model.FunctionWithBody) *ast.Node,
	hasIdempotencyGuard func(handler model.FunctionWithBody) bool,
) {
	registration := directWebhook(context.FS(), call, context.Checker)
	if registration == nil {
		return
	}
	callbacks := expressCallbacksForArguments(registration.callbackArgs, context.Checker)
	// Inserts before a recognized guard are unguarded. Without a guard only callbacks on the delivery
	// path can insert: a recognized guard or an Express middleware chain callback that cannot receive
	// `next` stops the chain. A controller tuple such as Adonis' `[Controller, 'action']` is a single
	// handler argument, not a middleware chain, and a callback array is flattened first so its members
	// count as the chain.
	middlewareChain := len(callbacks) > 1
	inspected := []model.FunctionWithBody{}
	guarded := false
	chainEnded := false
	for _, callback := range callbacks {
		inspected = append(inspected, callback)
		if hasIdempotencyGuard != nil && hasIdempotencyGuard(callback) {
			guarded = true
			break
		}
		if middlewareChain && cannotContinueRoute(callback) {
			chainEnded = true
			break
		}
	}
	for _, callback := range inspected {
		insert := findUnguardedInsert(callback)
		if insert == nil {
			continue
		}
		location := call
		if ast.GetSourceFileOfNode(insert) == ast.GetSourceFileOfNode(call) {
			location = insert
		}
		coreuncaught.ReportWebhookInsert(location, registration.route, context.Context)
		return
	}
	if guarded || chainEnded {
		return
	}
	insert := findUnguardedInsert(registration.handler)
	if insert == nil {
		return
	}
	// A controller action in another file is reported at the route that names it.
	location := call
	if ast.GetSourceFileOfNode(insert) == ast.GetSourceFileOfNode(call) {
		location = insert
	}
	coreuncaught.ReportWebhookInsert(location, registration.route, context.Context)
}

// checkWebhookIdempotency: hasIdempotencyGuard is nil where the TypeScript omits it.
func checkWebhookIdempotency(
	call *ast.Node,
	context *model.PerformanceRuleContext,
	findUnguardedInsert func(handler model.FunctionWithBody) *ast.Node,
	hasIdempotencyGuard func(handler model.FunctionWithBody) bool,
) {
	member := requestframework.MemberCall(call)
	if member == nil || member.Callee.Name().Text() == "" {
		return
	}
	method := member.Callee.Name().Text()
	if method == "post" {
		checkPostWebhook(call, context, findUnguardedInsert, hasIdempotencyGuard)
		return
	}
	if method != "use" && method != "register" {
		return
	}
	reportedRoutes := map[string]bool{}
	for _, webhook := range mountedWebhooks(context.FS(), call, method, context.Checker, hasIdempotencyGuard) {
		if reportedRoutes[webhook.route] || findUnguardedInsert(webhook.handler) == nil {
			continue
		}
		reportedRoutes[webhook.route] = true
		coreuncaught.ReportWebhookInsert(call, webhook.route, context.Context)
	}
}
