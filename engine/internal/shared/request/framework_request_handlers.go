// Port of lib/performance/request/framework-request-handlers.ts.
// Request handlers of Koa, SvelteKit, Remix / React Router, Nuxt (h3) and AdonisJS. The shared
// detector in request-handlers.ts asks here after its own shapes. Each framework needs its own
// evidence: a registration call, a framework file location, or an import.
package request

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// FrameworkHandlerKindValue is the FrameworkHandlerKind type of framework-request-handlers.ts. The empty string stands
// for the TS `undefined`.
type FrameworkHandlerKindValue string

const (
	FrameworkHandlerKindKoa       FrameworkHandlerKindValue = "koa"
	FrameworkHandlerKindSveltekit FrameworkHandlerKindValue = "sveltekit"
	FrameworkHandlerKindRemix     FrameworkHandlerKindValue = "remix"
	FrameworkHandlerKindH3        FrameworkHandlerKindValue = "h3"
	FrameworkHandlerKindAdonis    FrameworkHandlerKindValue = "adonis"
)

var koaRouteMethods = map[string]bool{
	"get": true, "post": true, "put": true, "patch": true, "delete": true, "del": true, "all": true, "head": true,
	"options": true, "use": true,
}
var koaPackages = jsre.MustCompile(`^(?:koa|@koa\/router|koa-router)$`, "")
var koaRouterPackages = map[string]bool{"@koa/router": true, "koa-router": true}
var koaAssignedFields = map[string]bool{"body": true, "status": true, "type": true}
var koaInputFields = map[string]bool{"query": true, "params": true}
var koaContextCalls = map[string]bool{"redirect": true, "throw": true, "assert": true}

const koaContextName = "ctx"
const responseBody = "body"

// SvelteKit server modules. A universal `+page.ts` load also runs in the browser, so it is not one.
var sveltekitServerFile = jsre.MustCompile(`(?:^|[/\\])\+(server|page\.server|layout\.server)\.[cm]?[jt]s$`, "")

const sveltekitEndpointModule = "server"
const sveltekitActionsModule = "page.server"

var sveltekitEndpoints = map[string]bool{
	"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true, "HEAD": true, "OPTIONS": true, "fallback": true,
}

const sveltekitLoad = "load"
const sveltekitActions = "actions"

var remixExports = map[string]bool{"loader": true, "action": true}

// Remix runs a route module's `loader` and `action` on the server. React Router does so in framework
// mode, which its server adapters and route typegen (`./+types/<route>`) mark.
var remixAdapters = jsre.MustCompile(`^(?:@remix-run\/|@react-router\/)`, "")
var remixRouteTypes = jsre.MustCompile(`^\.\/\+types\/`, "")
var reactRouterRoute = jsre.MustCompile(`(?:^|[/\\])app[/\\]routes[/\\]`, "")

const reactRouterPackage = "react-router"

var h3Factories = map[string]bool{"defineEventHandler": true, "eventHandler": true, "defineCachedEventHandler": true}
var h3Modules = map[string]bool{"h3": true, "nitropack": true, "nitropack/runtime": true, "#imports": true}

const h3HandlerMember = "handler"

// h3's `send(event, data)` writes the data to the response itself.
const h3Send = "send"

// Nuxt and Nitro auto-import the factories in these folders only.
var nuxtServerFile = jsre.MustCompile(`(?:^|[/\\])server[/\\](?:api|routes|middleware)[/\\]`, "")
var adonisControllerFile = jsre.MustCompile(`(?:^|[/\\])app[/\\]controllers[/\\]`, "")
var adonisContextModule = jsre.MustCompile(`^(?:@adonisjs\/(?:core(?:\/http)?|http-server)|@ioc:Adonis\/Core\/HttpContext)$`, "")
var adonisRouterModules = jsre.MustCompile(`^(?:@adonisjs\/(?:core\/services\/router|http-server)|@ioc:Adonis\/Core\/Route)$`, "")
var adonisRouteMethods = map[string]bool{
	"get": true, "post": true, "put": true, "patch": true, "delete": true, "any": true, "head": true, "options": true,
	"route": true,
}
var adonisContextTypes = map[string]bool{"HttpContext": true, "HttpContextContract": true}
var adonisContextFields = map[string]bool{"request": true, "response": true, "params": true}

// `response.ok(rows)` and its siblings are the AdonisJS senders that carry the body they are given.
var adonisResponseMethods = map[string]bool{"ok": true, "created": true, "accepted": true}

const adonisResponseField = "response"

// `json(rows)` and React Router's `data(rows)` wrap the rows in the response.
var responseHelperJSON = jsre.MustCompile(`^(?:@sveltejs\/kit|@remix-run\/(?:node|cloudflare|deno|server-runtime))$`, "")
var responseHelperData = jsre.MustCompile(`^(?:react-router|@remix-run\/(?:node|cloudflare|deno|server-runtime))$`, "")

const unroutableModifiers = ast.ModifierFlagsPrivate | ast.ModifierFlagsProtected | ast.ModifierFlagsStatic

// `=`, `??=`, `||=` and `&&=` write the assigned value into the response body.
func isValueAssignmentOperator(kind ast.Kind) bool {
	switch kind {
	case ast.KindEqualsToken, ast.KindQuestionQuestionEqualsToken, ast.KindBarBarEqualsToken,
		ast.KindAmpersandAmpersandEqualsToken:
		return true
	}
	return false
}

func koaBodyReceiver(value *ast.Node) *ast.Node {
	node := skipOuterExpressions(value)
	if node.Kind != ast.KindPropertyAccessExpression || node.Name().Text() != responseBody {
		return nil
	}
	owner := skipOuterExpressions(node.Expression())
	root := owner
	if owner.Kind == ast.KindPropertyAccessExpression && owner.Name().Text() == "response" {
		root = owner.Expression()
	}
	if root.Kind == ast.KindIdentifier && root.Text() == koaContextName {
		return root
	}
	return nil
}

func isKoaOnlyUse(node *ast.Node, handler *ast.Node) bool {
	if node.Kind != ast.KindPropertyAccessExpression {
		return false
	}
	parent := node.Parent
	isAssigned := parent.Kind == ast.KindBinaryExpression && parent.AsBinaryExpression().Left == node &&
		isValueAssignmentOperator(parent.AsBinaryExpression().OperatorToken.Kind)
	if isAssigned {
		if body := koaBodyReceiver(node); body != nil {
			return securitybindings.BindingScopeOf(body) == handler
		}
	}
	receiver := node.Expression()
	if receiver.Kind != ast.KindIdentifier || receiver.Text() != koaContextName {
		return false
	}
	if securitybindings.BindingScopeOf(receiver) != handler {
		return false
	}
	if node.Name().Text() == "request" || koaInputFields[node.Name().Text()] ||
		(isAssigned && koaAssignedFields[node.Name().Text()]) {
		return true
	}
	return parent.Kind == ast.KindCallExpression && parent.Expression() == node && koaContextCalls[node.Name().Text()]
}

// A nested function that declares its own `ctx` reads that binding, so its uses do not count.
func usesKoaContext(body *ast.Node, handler *ast.Node) bool {
	redeclares := func(node *ast.Node) bool {
		if !ast.IsFunctionLike(node) {
			return false
		}
		for _, parameter := range tsx.Parameters(node) {
			if parameter.Name().Kind == ast.KindIdentifier && parameter.Name().Text() == koaContextName {
				return true
			}
		}
		return false
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		return isKoaOnlyUse(node, handler) || (!redeclares(node) && tsx.ForEachChildUntil(node, visit))
	}
	return tsx.ForEachChildUntil(body, visit)
}

// koaTypePackage returns the module; "" is undefined.
func koaTypePackage(typeNode *ast.Node) string {
	if typeNode == nil || typeNode.Kind != ast.KindTypeReference {
		return ""
	}
	name := typeNode.AsTypeReferenceNode().TypeName
	var binding *FrameworkImport
	if name.Kind == ast.KindIdentifier {
		binding = bindingOf(name)
	} else {
		qualified := name.AsQualifiedName()
		binding = memberOf(qualified.Left, qualified.Right.Text())
	}
	if binding != nil && koaPackages.Test(binding.Module) {
		return binding.Module
	}
	return ""
}

func declaredKoaTypePackage(identifier *ast.Node) string {
	scope := securitybindings.BindingScopeOf(identifier)
	if scope == nil {
		return ""
	}
	if ast.IsFunctionLike(scope) {
		for _, parameter := range tsx.Parameters(scope) {
			if parameter.Name().Kind == ast.KindIdentifier && parameter.Name().Text() == identifier.Text() {
				return koaTypePackage(tsx.DeclaredType(parameter))
			}
		}
	}
	if declaration := findVariableDeclarationInScope(scope, identifier.Text()); declaration != nil {
		return koaTypePackage(tsx.DeclaredType(declaration))
	}
	return ""
}

// isJSDocCast reports the as or satisfies expression typescript-go synthesizes from a JSDoc `@type` or `@satisfies` tag.
// The cast itself carries no Reparsed flag at the pinned typescript-go; its type does (as in ast.IsJSDocTypeAssertion).
func isJSDocCast(node *ast.Node) bool {
	if node.Kind != ast.KindAsExpression && node.Kind != ast.KindSatisfiesExpression {
		return false
	}
	return node.Type() != nil && tsx.IsReparsed(node.Type())
}

// Single-file AST limitation: imported router instances without a local `new Koa()` /
// `new Router()` initializer or Koa/Router type annotation lack single-file provenance and are
// not matched to avoid false positives.
func koaReceiverPackage(receiver *ast.Node) string {
	raw := receiver
	// A JSDoc cast of a JavaScript file is a parenthesized expression in the TypeScript tree.
	for raw.Kind == ast.KindParenthesizedExpression || isJSDocCast(raw) {
		raw = raw.Expression()
	}
	if raw.Kind == ast.KindAsExpression || raw.Kind == ast.KindSatisfiesExpression {
		if typed := koaTypePackage(raw.Type()); typed != "" {
			return typed
		}
	}
	value := skipOuterExpressions(receiver)
	if value.Kind == ast.KindIdentifier {
		if typed := declaredKoaTypePackage(value); typed != "" {
			return typed
		}
	}
	initializer := value
	if value.Kind == ast.KindIdentifier {
		initializer = nonReassignedInitializer(value)
	}
	if initializer == nil || initializer.Kind != ast.KindNewExpression {
		return ""
	}
	constructorImport := apiImport(skipOuterExpressions(initializer.Expression()))
	if constructorImport != nil && !constructorImport.TypeOnly && koaPackages.Test(constructorImport.Module) {
		return constructorImport.Module
	}
	return ""
}

func isKoaRoutePathNode(node *ast.Node, active *jskit.Set[*ast.Node], memo map[*ast.Node]bool) bool {
	if !ast.IsExpression(node) {
		return false
	}
	value := skipOuterExpressions(node)
	if cached, ok := memo[value]; ok {
		return cached
	}
	if active.Has(value) {
		return false
	}

	resolved := value
	if value.Kind == ast.KindIdentifier {
		resolved = nonReassignedInitializer(value)
	}
	if resolved == nil {
		result := value.Kind == ast.KindIdentifier
		memo[value] = result
		return result
	}

	if resolvedCached, ok := memo[resolved]; ok {
		memo[value] = resolvedCached
		return resolvedCached
	}
	if active.Has(resolved) {
		return false
	}

	active.Add(value)
	active.Add(resolved)
	result := false
	if ast.IsStringLiteralLike(resolved) {
		result = strings.HasPrefix(resolved.Text(), "/")
	} else if resolved.Kind == ast.KindRegularExpressionLiteral {
		result = true
	} else if resolved.Kind == ast.KindArrayLiteralExpression {
		elements := resolved.Elements()
		result = len(elements) > 0
		if result {
			for _, element := range elements {
				if !isKoaRoutePathNode(element, active, memo) {
					result = false
					break
				}
			}
		}
	}
	active.Delete(value)
	active.Delete(resolved)
	memo[value] = result
	memo[resolved] = result
	return result
}

func isKoaRoutePath(node *ast.Node) bool {
	return isKoaRoutePathNode(node, jskit.NewSet[*ast.Node](), map[*ast.Node]bool{})
}

func isKoaMethodList(node *ast.Node) bool {
	value := skipOuterExpressions(node)
	resolved := value
	if value.Kind == ast.KindIdentifier {
		resolved = nonReassignedInitializer(value)
	}
	if resolved == nil {
		return value.Kind == ast.KindIdentifier
	}
	if resolved.Kind != ast.KindArrayLiteralExpression || len(resolved.Elements()) == 0 {
		return false
	}
	for _, method := range resolved.Elements() {
		if !ast.IsStringLiteralLike(method) || !koaRouteMethods[jskit.ToLowerCase(method.Text())] {
			return false
		}
	}
	return true
}

func isKoaRegisterSlot(call *ast.Node, position int) bool {
	arguments := tsx.Arguments(call)
	if position < 2 || len(arguments) < 2 {
		return false
	}
	route, methods := arguments[0], arguments[1]
	return isKoaRoutePath(route) && isKoaMethodList(methods)
}

func isKoaRegistrationSlot(call *ast.Node, access *ast.Node, position int) bool {
	method := access.Name().Text()
	if position < 0 || (!koaRouteMethods[method] && method != "register") {
		return false
	}
	owner := koaReceiverPackage(access.Expression())
	if owner == "" {
		return false
	}
	if method == "use" {
		return true
	}
	if !koaRouterPackages[owner] {
		return false
	}
	if method == "register" {
		return isKoaRegisterSlot(call, position)
	}
	arguments := tsx.Arguments(call)
	if position > len(arguments) {
		position = len(arguments)
	}
	for _, argument := range arguments[:position] {
		if isKoaRoutePath(argument) {
			return true
		}
	}
	return false
}

var namedKoaHandlers rule.Memo[*ast.SourceFile, *HandlerBindings]
var namedH3Handlers rule.Memo[*ast.SourceFile, *HandlerBindings]
var namedSvelteKitActions rule.Memo[*ast.SourceFile, *HandlerBindings]

func collectNamedKoaHandlers(node *ast.Node, handlers *HandlerBindings) {
	if node.Kind != ast.KindCallExpression {
		return
	}
	access := node.Expression()
	if access.Kind != ast.KindPropertyAccessExpression {
		return
	}
	for position, argument := range tsx.Arguments(node) {
		if isKoaRegistrationSlot(node, access, position) {
			recordNamedHandler(argument, handlers)
		}
	}
}

// koaSlot is the object koaSlotArgument returns.
type koaSlot struct {
	call     *ast.Node
	access   *ast.Node
	position int
}

func koaSlotArgument(fn *ast.Node) *koaSlot {
	node := fn
	// One wrapper per step, as TypeScript shapes the tree: a JSDoc cast is only its parentheses.
	for parent := tsx.Parent(node); parent != nil &&
		(skipOuterExpressions(parent) == node || parent.Kind == ast.KindArrayLiteralExpression); parent = tsx.Parent(node) {
		node = parent
	}
	call := tsx.Parent(node)
	if call == nil || call.Kind != ast.KindCallExpression || call.Expression().Kind != ast.KindPropertyAccessExpression {
		return nil
	}
	position := -1
	for index, argument := range tsx.Arguments(call) {
		if argument == node {
			position = index
			break
		}
	}
	if position < 0 {
		return nil
	}
	return &koaSlot{call: call, access: call.Expression(), position: position}
}

// IsKoaRegistration is isKoaRegistration of framework-request-handlers.ts.
func IsKoaRegistration(fn *ast.Node) bool {
	if slot := koaSlotArgument(fn); slot != nil {
		return isKoaRegistrationSlot(slot.call, slot.access, slot.position)
	}

	file := ast.GetSourceFileOfNode(fn)
	return importsFrom(file, koaPackages) &&
		isRegisteredHandler(fn, namedHandlerBindings(file, &namedKoaHandlers, collectNamedKoaHandlers))
}

func isKoaHandler(fn *ast.Node) bool {
	parameters := tsx.Parameters(fn)
	if len(parameters) == 0 || len(parameters) > 2 {
		return false
	}
	context := parameters[0]
	if context.Name().Kind != ast.KindIdentifier || context.Name().Text() != koaContextName {
		return false
	}
	return IsKoaRegistration(fn) && fn.Body() != nil && usesKoaContext(fn.Body(), fn)
}

func isExportedSvelteKitActionsObject(objectLiteral *ast.Node) bool {
	actions := objectLiteral
	for actions.Parent.Kind == ast.KindParenthesizedExpression || actions.Parent.Kind == ast.KindSatisfiesExpression ||
		actions.Parent.Kind == ast.KindAsExpression {
		actions = actions.Parent
	}
	declaration := actions.Parent
	if declaration.Kind != ast.KindVariableDeclaration {
		return false
	}
	for _, name := range exportedNames(declaration) {
		if name == sveltekitActions {
			return true
		}
	}
	return false
}

func collectNamedSvelteKitActions(node *ast.Node, handlers *HandlerBindings) {
	if node.Kind != ast.KindObjectLiteralExpression || !isExportedSvelteKitActionsObject(node) {
		return
	}
	// Only the members a read actually gets are actions: a later duplicate replaces an earlier one,
	// and a spread may replace any member written before it, which this file cannot resolve.
	effective := jskit.NewSet[*ast.Node]()
	seen := map[string]bool{}
	properties := node.Properties()
	for index := len(properties) - 1; index >= 0; index-- {
		property := properties[index]
		if property.Kind == ast.KindSpreadAssignment {
			break
		}
		key, ok := staticPropertyName(property.Name())
		if !ok {
			break
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		effective.Add(property)
	}
	for _, property := range effective.Values() {
		if property.Kind == ast.KindShorthandPropertyAssignment {
			recordNamedHandler(property.Name(), handlers)
		} else if property.Kind == ast.KindPropertyAssignment {
			recordNamedHandler(property.Initializer(), handlers)
		}
	}
}

// The action a reader of the exported object gets for this member's name, not an overridden one.
func isEffectiveSvelteKitActionMember(object *ast.Node, member *ast.Node) bool {
	key, ok := staticPropertyName(member.Name())
	if !ok {
		return false
	}
	property, _ := effectiveProperty(object, key)
	return property == member
}

// `export const actions = { default: async (event) => … }`, possibly with `satisfies Actions`.
func isSvelteKitAction(fn *ast.Node) bool {
	var member *ast.Node
	if fn.Kind == ast.KindMethodDeclaration {
		member = fn
	} else if fn.Parent.Kind == ast.KindPropertyAssignment && fn.Parent.Initializer() == fn {
		member = fn.Parent
	}
	if member != nil && member.Parent.Kind == ast.KindObjectLiteralExpression &&
		isExportedSvelteKitActionsObject(member.Parent) {
		return isEffectiveSvelteKitActionMember(member.Parent, member)
	}
	file := ast.GetSourceFileOfNode(fn)
	return isRegisteredHandler(fn, namedHandlerBindings(file, &namedSvelteKitActions, collectNamedSvelteKitActions))
}

func isSvelteKitHandler(fn *ast.Node) bool {
	match := sveltekitServerFile.Exec(ast.GetSourceFileOfNode(fn).FileName())
	if match == nil {
		return false
	}
	module, _ := match.Group(1)
	if module == "" {
		return false
	}
	exported := handlerExportNames(fn)
	if module == sveltekitEndpointModule {
		for _, name := range exported {
			if sveltekitEndpoints[name] {
				return true
			}
		}
		return false
	}
	for _, name := range exported {
		if name == sveltekitLoad {
			return true
		}
	}
	return module == sveltekitActionsModule && isSvelteKitAction(fn)
}

func isReactRouterData(node *ast.Node) bool {
	if node.Kind != ast.KindCallExpression {
		return false
	}
	binding := apiImport(skipOuterExpressions(node.Expression()))
	return binding != nil && binding.Module == reactRouterPackage && binding.Imported == "data" && !binding.TypeOnly
}

func returnsReactRouterData(node *ast.Node) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if node.Kind == ast.KindReturnStatement {
		return node.Expression() != nil && isReactRouterData(skipOuterExpressions(node.Expression()))
	}
	return tsx.ForEachChildUntil(node, returnsReactRouterData)
}

// Cache only file-level evidence. Each function needs its own export and return-value checks.
type remixRouteInfo struct {
	hasGeneratedTypes bool
	isCandidate       bool
}

var remixRoutes rule.Memo[*ast.SourceFile, remixRouteInfo]

func isRemixHandler(fn *ast.Node) bool {
	file := ast.GetSourceFileOfNode(fn)
	route := remixRoutes.Get(file, func() remixRouteInfo {
		generated := importsFrom(file, remixRouteTypes)
		return remixRouteInfo{
			hasGeneratedTypes: generated,
			isCandidate:       generated || reactRouterRoute.Test(file.FileName()),
		}
	})
	if !route.isCandidate {
		return false
	}
	hasExport := false
	for _, name := range handlerExportNames(fn) {
		if remixExports[name] {
			hasExport = true
			break
		}
	}
	if !hasExport {
		return false
	}
	return route.hasGeneratedTypes ||
		importsFrom(file, remixAdapters) ||
		(fn.Body() != nil && (isReactRouterData(fn.Body()) || returnsReactRouterData(fn.Body())))
}

// H3HelperName is h3HelperName of framework-request-handlers.ts; "" is undefined.
func H3HelperName(callee *ast.Node, names map[string]bool) string {
	binding := apiImport(callee)
	if binding != nil {
		if !binding.TypeOnly && h3Modules[binding.Module] && names[binding.Imported] {
			return binding.Imported
		}
		return ""
	}
	if callee.Kind != ast.KindIdentifier || !names[callee.Text()] ||
		!nuxtServerFile.Test(ast.GetSourceFileOfNode(callee).FileName()) {
		return ""
	}
	if _, declared := lexicalConstInitializer(callee); !declared {
		return callee.Text()
	}
	return ""
}

func isH3FactoryCall(call *ast.Node) bool {
	return H3HelperName(skipOuterExpressions(call.Expression()), h3Factories) != ""
}

// `defineEventHandler({ handler: fn })` takes the callback in the options object's `handler` member.
func h3OptionsCall(node *ast.Node) *ast.Node {
	property := node.Parent
	if property.Kind != ast.KindPropertyAssignment || property.Initializer() != node ||
		property.Name().Kind != ast.KindIdentifier || property.Name().Text() != h3HandlerMember {
		return nil
	}
	options := property.Parent
	if options.Kind != ast.KindObjectLiteralExpression {
		return nil
	}
	if effective, _ := effectiveProperty(options, h3HandlerMember); effective != property {
		return nil
	}
	call := options.Parent
	if call != nil && call.Kind == ast.KindCallExpression {
		if arguments := tsx.Arguments(call); len(arguments) > 0 && arguments[0] == options {
			return call
		}
	}
	return nil
}

func collectNamedH3Handlers(node *ast.Node, handlers *HandlerBindings) {
	if node.Kind != ast.KindCallExpression || !isH3FactoryCall(node) {
		return
	}
	var argument *ast.Node
	if arguments := tsx.Arguments(node); len(arguments) > 0 {
		argument = arguments[0]
	}
	var options *ast.Node
	if argument != nil {
		options = skipOuterExpressions(argument)
	}
	if options != nil && options.Kind == ast.KindObjectLiteralExpression {
		property, unknown := effectiveProperty(options, h3HandlerMember)
		if property == nil || unknown {
			return
		}
		if property.Kind == ast.KindMethodDeclaration {
			handlers.ViaMember.Add(property)
		} else if property.Kind == ast.KindPropertyAssignment {
			recordNamedHandler(property.Initializer(), handlers)
		} else {
			recordNamedHandler(property.Name(), handlers)
		}
		return
	}
	recordNamedHandler(argument, handlers)
}

var h3ImportFiles rule.Memo[*ast.SourceFile, bool]

func importsH3(file *ast.SourceFile) bool {
	return h3ImportFiles.Get(file, func() bool {
		for _, binding := range importBindings(file).Values() {
			if !binding.TypeOnly && h3Modules[binding.Module] {
				return true
			}
		}
		return false
	})
}

// A proven h3 import or an unshadowed Nuxt auto-import in a server file.
func isH3EventHandler(fn *ast.Node) bool {
	node := fn
	for node.Parent != nil && skipOuterExpressions(node.Parent) == fn {
		node = node.Parent
	}
	var call *ast.Node
	if parent := node.Parent; parent.Kind == ast.KindCallExpression && len(tsx.Arguments(parent)) > 0 &&
		tsx.Arguments(parent)[0] == node {
		call = parent
	} else {
		call = h3OptionsCall(node)
	}
	if call != nil {
		return isH3FactoryCall(call)
	}
	file := ast.GetSourceFileOfNode(fn)
	if !importsH3(file) && !nuxtServerFile.Test(file.FileName()) {
		return false
	}
	return isRegisteredHandler(fn, namedHandlerBindings(file, &namedH3Handlers, collectNamedH3Handlers))
}

func isAdonisContextType(typeNode *ast.Node) bool {
	if typeNode == nil || typeNode.Kind != ast.KindTypeReference {
		return false
	}
	name := typeNode.AsTypeReferenceNode().TypeName
	var binding *FrameworkImport
	if name.Kind == ast.KindIdentifier {
		binding = bindingOf(name)
	} else {
		qualified := name.AsQualifiedName()
		binding = memberOf(qualified.Left, qualified.Right.Text())
	}
	return binding != nil && adonisContextModule.Test(binding.Module) && adonisContextTypes[binding.Imported]
}

// usesAdonisContextFields takes requiredName "" for the TS `undefined`.
func usesAdonisContextFields(fn *ast.Node, name *ast.Node, requiredName string) bool {
	if name.Kind != ast.KindIdentifier || fn.Body() == nil {
		return false
	}
	if requiredName != "" && name.Text() != requiredName {
		return false
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		if node.Kind == ast.KindPropertyAccessExpression &&
			node.Expression().Kind == ast.KindIdentifier &&
			node.Expression().Text() == name.Text() &&
			securitybindings.BindingScopeOf(node.Expression()) == fn &&
			adonisContextFields[node.Name().Text()] {
			return true
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return tsx.ForEachChildUntil(fn.Body(), visit)
}

func usesUntypedAdonisContext(fn *ast.Node, name *ast.Node) bool {
	return importsFrom(ast.GetSourceFileOfNode(fn), adonisContextModule) && usesAdonisContextFields(fn, name, "ctx")
}

func destructuresAdonisContext(name *ast.Node) bool {
	if name.Kind != ast.KindObjectBindingPattern {
		return false
	}
	for _, element := range name.Elements() {
		key := element.AsBindingElement().PropertyName
		if key == nil {
			key = element.Name()
		}
		if key.Kind == ast.KindIdentifier && adonisContextFields[key.Text()] {
			return true
		}
	}
	return false
}

func isAdonisRouterReceiver(receiver *ast.Node) bool {
	imported := apiImport(skipOuterExpressions(receiver))
	return imported != nil && !imported.TypeOnly && adonisRouterModules.Test(imported.Module)
}

// Inline Adonis route callback: `router.get('/path', async ({ request }) => ...)`.
func isAdonisRouteCallback(fn *ast.Node) bool {
	call := fn.Parent
	if call == nil || call.Kind != ast.KindCallExpression || call.Expression().Kind != ast.KindPropertyAccessExpression {
		return false
	}
	if !adonisRouteMethods[call.Expression().Name().Text()] {
		return false
	}
	arguments := tsx.Arguments(call)
	position := -1
	for index, argument := range arguments {
		if argument == fn {
			position = index
			break
		}
	}
	if position < 1 || !ast.IsStringLiteralLike(arguments[0]) {
		return false
	}
	parameters := tsx.Parameters(fn)
	if len(parameters) == 0 {
		return false
	}
	context := parameters[0]
	contextType := tsx.DeclaredType(context)
	hasAdonisType := isAdonisContextType(contextType)
	if !hasAdonisType && !isAdonisRouterReceiver(call.Expression().Expression()) {
		return false
	}
	return hasAdonisType ||
		destructuresAdonisContext(context.Name()) ||
		(contextType == nil && usesAdonisContextFields(fn, context.Name(), ""))
}

// Adonis routes `[Controller, 'method']` only to public instance methods of a controller class.
func isAdonisControllerAction(fn *ast.Node) bool {
	if fn.Kind != ast.KindMethodDeclaration || !ast.IsClassLike(fn.Parent) || fn.Name().Kind == ast.KindPrivateIdentifier {
		return false
	}
	if ast.GetCombinedModifierFlags(fn)&unroutableModifiers != 0 {
		return false
	}
	if !adonisControllerFile.Test(ast.GetSourceFileOfNode(fn).FileName()) {
		return false
	}
	parameters := tsx.Parameters(fn)
	if len(parameters) == 0 {
		return false
	}
	context := parameters[0]
	contextType := tsx.DeclaredType(context)
	return isAdonisContextType(contextType) ||
		destructuresAdonisContext(context.Name()) ||
		(contextType == nil && usesUntypedAdonisContext(fn, context.Name()))
}

// handlerKinds is the WeakMap of the same name; the kind is a pure function of the function node.
var handlerKinds rule.Memo[*ast.Node, FrameworkHandlerKindValue]

func computeKind(fn *ast.Node) FrameworkHandlerKindValue {
	if isAdonisControllerAction(fn) || isAdonisRouteCallback(fn) {
		return FrameworkHandlerKindAdonis
	}
	if isSvelteKitHandler(fn) {
		return FrameworkHandlerKindSveltekit
	}
	if isRemixHandler(fn) {
		return FrameworkHandlerKindRemix
	}
	if isH3EventHandler(fn) {
		return FrameworkHandlerKindH3
	}
	if isKoaHandler(fn) {
		return FrameworkHandlerKindKoa
	}
	return ""
}

// FrameworkHandlerKind is frameworkHandlerKind of framework-request-handlers.ts: which of these frameworks registers
// `fn` as a request handler, if any; "" is undefined.
func FrameworkHandlerKind(fn *ast.Node) FrameworkHandlerKindValue {
	if fn.Body() == nil {
		return ""
	}
	return handlerKinds.Get(fn, func() FrameworkHandlerKindValue { return computeKind(fn) })
}

// IsKoaBodyWrite is isKoaBodyWrite of framework-request-handlers.ts: `ctx.body = value` (or logical assignment) in a
// Koa handler sends `value`.
func IsKoaBodyWrite(assignment *ast.Node, value *ast.Node, handler *ast.Node) bool {
	binary := assignment.AsBinaryExpression()
	if binary.Right != value || !isValueAssignmentOperator(binary.OperatorToken.Kind) {
		return false
	}
	receiver := koaBodyReceiver(binary.Left)
	return receiver != nil &&
		FrameworkHandlerKind(handler) == FrameworkHandlerKindKoa &&
		securitybindings.BindingScopeOf(receiver) == handler &&
		tsx.FindAncestor(assignment, ast.IsFunctionLike) == handler
}

// IsFrameworkResponseCall is isFrameworkResponseCall of framework-request-handlers.ts: `json(rows)` from
// `@sveltejs/kit` or Remix, or `data(rows)` from React Router.
func IsFrameworkResponseCall(call *ast.Node) bool {
	imported := apiImport(skipOuterExpressions(call.Expression()))
	if imported == nil || imported.TypeOnly {
		return false
	}
	switch imported.Imported {
	case "json":
		return responseHelperJSON.Test(imported.Module)
	case "data":
		return responseHelperData.Test(imported.Module)
	}
	return false
}

// IsH3SendCall is isH3SendCall of framework-request-handlers.ts: `send(event, rows)` from h3 answers the request with
// `rows`, so it is a response sink.
func IsH3SendCall(call *ast.Node, value *ast.Node) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) < 2 || arguments[1] != value {
		return false
	}
	imported := apiImport(skipOuterExpressions(call.Expression()))
	return imported != nil && !imported.TypeOnly && imported.Imported == h3Send && h3Modules[imported.Module]
}

// The response object an AdonisJS action receives: the `response` member of its destructured
// context parameter, whether or not it is aliased.
func destructuredAdonisResponses(handler *ast.Node) []*ast.Node {
	found := []*ast.Node{}
	for _, parameter := range tsx.Parameters(handler) {
		if parameter.Name().Kind != ast.KindObjectBindingPattern {
			continue
		}
		for _, element := range parameter.Name().Elements() {
			if element.Kind == ast.KindOmittedExpression || element.AsBindingElement().DotDotDotToken != nil {
				continue
			}
			key := element.AsBindingElement().PropertyName
			if key == nil {
				key = element.Name()
			}
			if key.Kind == ast.KindIdentifier && key.Text() == adonisResponseField &&
				element.Name().Kind == ast.KindIdentifier {
				found = append(found, element.Name())
			}
		}
	}
	return found
}

func isDirectParameter(identifier *ast.Node, handler *ast.Node) bool {
	for _, parameter := range tsx.Parameters(handler) {
		if parameter.Name().Kind == ast.KindIdentifier && parameter.Name().Text() == identifier.Text() {
			return true
		}
	}
	return false
}

// IsAdonisResponseCall is isAdonisResponseCall of framework-request-handlers.ts: `response.ok(rows)` in an Adonis
// controller, or the same sender reached as `ctx.response.ok(rows)`.
func IsAdonisResponseCall(call *ast.Node, handler *ast.Node) bool {
	if FrameworkHandlerKind(handler) != FrameworkHandlerKindAdonis {
		return false
	}
	callee := call.Expression()
	if callee.Kind != ast.KindPropertyAccessExpression || !adonisResponseMethods[callee.Name().Text()] {
		return false
	}
	receiver := skipOuterExpressions(callee.Expression())
	if receiver.Kind == ast.KindPropertyAccessExpression && receiver.Name().Text() == adonisResponseField {
		context := skipOuterExpressions(receiver.Expression())
		return context.Kind == ast.KindIdentifier && securitybindings.BindingScopeOf(context) == handler &&
			isDirectParameter(context, handler)
	}
	// Any other receiver has to be the context's response binding, not an unrelated local or object
	// that happens to be named `response`, `res` or `reply`.
	if receiver.Kind != ast.KindIdentifier || securitybindings.BindingScopeOf(receiver) != handler {
		return false
	}
	for _, response := range destructuredAdonisResponses(handler) {
		if response.Text() == receiver.Text() {
			return true
		}
	}
	return false
}
