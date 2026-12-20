package reportcontext

import (
	"regexp"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// This file is lib/performance/request/request-handlers.ts, the part that decides whether a function is a request
// handler, with fastify-receivers.ts.

var (
	routeDecorators        = setOf("Get", "Post", "Put", "Patch", "Delete", "All", "Head", "Options", "Query", "Mutation", "ResolveField")
	httpVerbExports        = setOf("GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS")
	routeMethods           = setOf("get", "post", "put", "patch", "delete", "all", "head", "options", "on", "route")
	legacyFastifyOptions   = setOf("handler", "preHandler", "onRequest", "preValidation", "preParsing")
	fastifyRequestHooks    = setOf("onRequest", "preParsing", "preValidation", "preHandler", "preSerialization", "onError", "onSend", "onResponse", "onTimeout", "onRequestAbort")
	typedRequestParameters = setOf("FastifyRequest", "NextApiRequest")
	honoContextMembers     = setOf("req", "json", "text", "html")
	trpcResolvers          = setOf("query", "mutation", "subscription")
)

const (
	useServerDirective = "use server"
	honoContextName    = "c"
)

var (
	requestParameterPattern  = regexp.MustCompile(`^_?req(?:uest)?$`)
	responseParameterPattern = regexp.MustCompile(`^(?:_?(?:res|response|reply)|h)$`)
	// `app/**/route.ts` (App Router) and `pages/api/**` (Pages Router) are handler files by location alone.
	nextRouteFilePattern    = regexp.MustCompile(`(?:^|[/\\])app[/\\](?:.*[/\\])?route\.[cm]?[jt]sx?$`)
	nextPagesAPIFilePattern = regexp.MustCompile(`(?:^|[/\\])pages[/\\]api[/\\].+\.[cm]?[jt]sx?$`)
	honoModulePattern       = regexp.MustCompile(`^@?hono(?:[/-]|$)`)
	fastifyModulePattern    = regexp.MustCompile(`^(?:fastify|@fastify/|fastify-)`)
	trpcProcedureBase       = regexp.MustCompile(`(?i)procedure$`)
	routePathPattern        = regexp.MustCompile(`^[/*]`)
)

// isFunctionLikeDeclaration is isFunctionLikeDeclaration of request-handlers.ts: the kinds that can carry a body.
func isFunctionLikeDeclaration(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindFunctionDeclaration, ast.KindMethodDeclaration, ast.KindGetAccessor, ast.KindSetAccessor,
		ast.KindConstructor, ast.KindFunctionExpression, ast.KindArrowFunction:
		return true
	}
	return false
}

// isMemberCall is isMemberCall of lib/shared/analysis/ast-helpers.ts.
func isMemberCall(node *ast.Node) bool {
	return node != nil && node.Kind == ast.KindCallExpression && node.Expression().Kind == ast.KindPropertyAccessExpression
}

func isStringLike(node *ast.Node) bool {
	return node != nil && ast.IsStringLiteralLike(node)
}

func parameterName(parameter *ast.Node) string {
	if parameter != nil && parameter.Name().Kind == ast.KindIdentifier {
		return parameter.Name().Text()
	}
	return ""
}

type nestImports struct {
	aliases    map[string]bool
	namespaces map[string]bool
}

// nestBindings is nestBindings of request-handlers.ts: the Nest route decorators a file imports under other names.
func nestBindings(source *sourceCache) *nestImports {
	if source.nest == nil {
		source.nest = collectNestBindings(source.file)
	}
	return source.nest
}

func collectNestBindings(file *ast.SourceFile) *nestImports {
	imports := &nestImports{aliases: map[string]bool{}, namespaces: map[string]bool{}}
	for _, statement := range file.Statements.Nodes {
		if statement.Kind != ast.KindImportDeclaration {
			continue
		}
		declaration := statement.AsImportDeclaration()
		if !isStringLike(declaration.ModuleSpecifier) {
			continue
		}
		module := declaration.ModuleSpecifier.Text()
		if module != "@nestjs/common" && module != "@nestjs/graphql" {
			continue
		}
		if declaration.ImportClause == nil || declaration.ImportClause.IsTypeOnly() {
			continue
		}
		bindings := declaration.ImportClause.AsImportClause().NamedBindings
		if bindings == nil {
			continue
		}
		if bindings.Kind == ast.KindNamespaceImport {
			imports.namespaces[bindings.Name().Text()] = true
			continue
		}
		for _, item := range bindings.AsNamedImports().Elements.Nodes {
			if item.IsTypeOnly() {
				continue
			}
			imported := item.AsImportSpecifier().PropertyName
			if imported == nil {
				imported = item.Name()
			}
			if routeDecorators[imported.Text()] {
				imports.aliases[item.Name().Text()] = true
			}
		}
	}
	return imports
}

// isRouteDecorator is isRouteDecorator of request-handlers.ts.
func isRouteDecorator(source *sourceCache, modifier *ast.Node) bool {
	if modifier.Kind != ast.KindDecorator || modifier.Expression().Kind != ast.KindCallExpression {
		return false
	}
	callee := modifier.Expression().Expression()
	if callee.Kind == ast.KindIdentifier && routeDecorators[callee.Text()] {
		return true
	}
	// File-level classes can use renamed or namespaced Nest imports without the packages being installed.
	declaration := modifier.Parent.Parent
	if declaration.Kind != ast.KindClassDeclaration || declaration.Parent.Kind != ast.KindSourceFile {
		return false
	}
	imports := nestBindings(source)
	if callee.Kind == ast.KindIdentifier {
		return imports.aliases[callee.Text()]
	}
	return callee.Kind == ast.KindPropertyAccessExpression && callee.Expression().Kind == ast.KindIdentifier &&
		imports.namespaces[callee.Expression().Text()] && routeDecorators[callee.Name().Text()]
}

// requiredModule is requiredModule of request-handlers.ts: the module a `require(...)` chain loads, or "".
func requiredModule(expression *ast.Node) string {
	if expression.Kind != ast.KindCallExpression {
		return ""
	}
	if !isIdentifierNamed(expression.Expression(), "require") {
		return requiredModule(expression.Expression())
	}
	arguments := callArguments(expression)
	if len(arguments) > 0 && isStringLike(arguments[0]) {
		return arguments[0].Text()
	}
	return ""
}

// importedModules is importedModules of request-handlers.ts: top-level `import ... from 'x'` and
// `const x = require('x')`, which are visible without installed packages.
func importedModules(source *sourceCache) []string {
	if !source.modulesKnown {
		source.modules = collectImportedModules(source.file)
		source.modulesKnown = true
	}
	return source.modules
}

func collectImportedModules(file *ast.SourceFile) []string {
	{
		var modules []string
		for _, statement := range file.Statements.Nodes {
			switch statement.Kind {
			case ast.KindImportDeclaration:
				if specifier := statement.AsImportDeclaration().ModuleSpecifier; isStringLike(specifier) {
					modules = append(modules, specifier.Text())
				}
			case ast.KindVariableStatement:
				for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
					if initializer := declaration.Initializer(); initializer != nil {
						if module := requiredModule(initializer); module != "" {
							modules = append(modules, module)
						}
					}
				}
			}
		}
		return modules
	}
}

func importsModule(source *sourceCache, modulePattern *regexp.Regexp) bool {
	for _, module := range importedModules(source) {
		if modulePattern.MatchString(module) {
			return true
		}
	}
	return false
}

// directivePrologue is directivePrologue of request-handlers.ts.
func directivePrologue(statements []*ast.Node) []string {
	var directives []string
	for _, statement := range statements {
		if statement.Kind != ast.KindExpressionStatement || statement.Expression().Kind != ast.KindStringLiteral {
			break
		}
		directives = append(directives, statement.Expression().Text())
	}
	return directives
}

func containsDirective(directives []string, wanted string) bool {
	for _, directive := range directives {
		if directive == wanted {
			return true
		}
	}
	return false
}

// hasNamedExportModifier is hasNamedExportModifier of framework-handler-imports.ts: exported, and not by default.
func hasNamedExportModifier(declaration *ast.Node) bool {
	flags := ast.GetCombinedModifierFlags(declaration)
	return flags&(ast.ModifierFlagsExport|ast.ModifierFlagsDefault) == ast.ModifierFlagsExport
}

// isDefaultExported is isDefaultExported of request-handlers.ts.
func isDefaultExported(source *sourceCache, node *ast.Node) bool {
	if hasModifierKind(node, ast.KindExportKeyword) && hasModifierKind(node, ast.KindDefaultKeyword) {
		return true
	}
	if node.Parent.Kind == ast.KindExportAssignment {
		return true
	}
	var name *ast.Node
	if node.Kind == ast.KindFunctionDeclaration {
		name = node.Name()
	} else if node.Parent.Kind == ast.KindVariableDeclaration {
		name = node.Parent.Name()
	}
	if name == nil || name.Kind != ast.KindIdentifier {
		return false
	}
	for _, statement := range source.file.Statements.Nodes {
		if statement.Kind == ast.KindExportAssignment && isIdentifierNamed(statement.Expression(), name.Text()) {
			return true
		}
	}
	return false
}

// exportedName is exportedName of request-handlers.ts: the name `fn` is exported under, or "".
func exportedName(fn *ast.Node) string {
	if fn.Kind == ast.KindFunctionDeclaration {
		if hasNamedExportModifier(fn) {
			return functionName(fn)
		}
		return ""
	}
	declaration := fn.Parent
	if declaration.Kind != ast.KindVariableDeclaration || declaration.Name().Kind != ast.KindIdentifier {
		return ""
	}
	statement := declaration.Parent.Parent
	if statement.Kind == ast.KindVariableStatement && hasModifierKind(statement, ast.KindExportKeyword) {
		return declaration.Name().Text()
	}
	return ""
}

func isNextRouteHandler(source *sourceCache, node *ast.Node) bool {
	exported := exportedName(node)
	return nextRouteFilePattern.MatchString(source.file.FileName()) && exported != "" && httpVerbExports[exported]
}

func isPagesAPIHandler(source *sourceCache, node *ast.Node) bool {
	return nextPagesAPIFilePattern.MatchString(source.file.FileName()) && len(node.Parameters()) > 0 &&
		isDefaultExported(source, node)
}

// isServerAction is isServerAction of request-handlers.ts: an exported async function of a file that starts with
// 'use server', or a function whose own body starts with it.
func isServerAction(source *sourceCache, node *ast.Node) bool {
	if body := node.Body(); body != nil && body.Kind == ast.KindBlock &&
		containsDirective(directivePrologue(body.Statements()), useServerDirective) {
		return true
	}
	if !hasModifierKind(node, ast.KindAsyncKeyword) {
		return false
	}
	fileIsServerOnly := containsDirective(directivePrologue(source.file.Statements.Nodes), useServerDirective)
	return fileIsServerOnly && (exportedName(node) != "" || isDefaultExported(source, node))
}

// routeCall is routeCall of request-handlers.ts: the `app.get(…)` or `app.use(…)` call that takes the function.
func routeCall(fn *ast.Node) *ast.Node {
	call := fn.Parent
	if !isMemberCall(call) {
		return nil
	}
	takesFunction := false
	for _, argument := range callArguments(call) {
		takesFunction = takesFunction || argument == fn
	}
	name := call.Expression().Name().Text()
	if !takesFunction || !(routeMethods[name] || name == "use") {
		return nil
	}
	return call
}

// hasRoutePath is hasRoutePath of request-handlers.ts: a path string comes before the function.
func hasRoutePath(call *ast.Node, fn *ast.Node) bool {
	for _, argument := range callArguments(call) {
		if argument == fn {
			return false
		}
		if isStringLike(argument) && routePathPattern.MatchString(argument.Text()) {
			return true
		}
	}
	return false
}

func usesHonoContext(fn *ast.Node, contextName string) bool {
	body := fn.Body()
	if body == nil {
		return false
	}
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		if node.Kind == ast.KindPropertyAccessExpression && isIdentifierNamed(node.Expression(), contextName) &&
			honoContextMembers[node.Name().Text()] {
			found = true
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	return found
}

// isHonoHandler is isHonoHandler of request-handlers.ts: `app.get('/x', (c) => ...)` and
// `app.use(async (c, next) => ...)` where the callback reads or answers through `c`.
func isHonoHandler(source *sourceCache, node *ast.Node) bool {
	call := routeCall(node)
	parameters := node.Parameters()
	if call == nil || len(parameters) == 0 {
		return false
	}
	contextName := parameterName(parameters[0])
	if contextName == "" {
		return false
	}
	isMiddleware := call.Expression().Name().Text() == "use"
	if !isMiddleware && !hasRoutePath(call, node) {
		return false
	}
	looksLikeHono := importsModule(source, honoModulePattern) || contextName == honoContextName
	return looksLikeHono && usesHonoContext(node, contextName)
}

// fastifyRouteOption is fastifyRouteOption of request-handlers.ts: the route option or hook name that holds `node`, or
// "".
func fastifyRouteOption(source *sourceCache, node *ast.Node) string {
	value := node.Parent
	if node.Kind == ast.KindMethodDeclaration {
		value = node
	}
	array := value.Kind == ast.KindArrayLiteralExpression
	if array {
		value = value.Parent
	}
	property := value
	if property.Kind != ast.KindPropertyAssignment && property.Kind != ast.KindMethodDeclaration {
		return ""
	}
	nameNode := property.Name()
	if nameNode.Kind != ast.KindIdentifier && !isStringLike(nameNode) {
		return ""
	}
	name := nameNode.Text()
	if !fastifyRequestHooks[name] && (array || name != "handler") {
		return ""
	}
	options := property.Parent
	if options.Kind != ast.KindObjectLiteralExpression {
		return ""
	}
	call := options.Parent
	if !isMemberCall(call) || !routeMethods[call.Expression().Name().Text()] {
		return ""
	}
	// New hook shapes need actual receiver evidence. The old route shapes keep their existing coverage.
	var fastify bool
	if array || !legacyFastifyOptions[name] {
		fastify = isProvenFastifyReceiver(source, call.Expression().Expression())
	} else {
		fastify = isFastifyReceiver(source, call)
	}
	if fastify {
		return name
	}
	return ""
}

func isFastifyReceiver(source *sourceCache, call *ast.Node) bool {
	receiver := call.Expression().Expression()
	return importsModule(source, fastifyModulePattern) || isIdentifierNamed(receiver, "fastify")
}

// fastifyHook is fastifyHook of request-handlers.ts: `app.addHook('onRequest', fn)`.
func fastifyHook(source *sourceCache, node *ast.Node) string {
	call := node.Parent
	if !isMemberCall(call) || call.Expression().Name().Text() != "addHook" {
		return ""
	}
	arguments := callArguments(call)
	if len(arguments) < 2 || !isStringLike(arguments[0]) || !fastifyRequestHooks[arguments[0].Text()] ||
		arguments[1] != node || !isProvenFastifyReceiver(source, call.Expression().Expression()) {
		return ""
	}
	return arguments[0].Text()
}

func isFastifyHandler(source *sourceCache, node *ast.Node) bool {
	if fastifyRouteOption(source, node) != "" || fastifyHook(source, node) != "" {
		return true
	}
	call := routeCall(node)
	if call == nil || len(node.Parameters()) == 0 || call.Expression().Name().Text() == "use" {
		return false
	}
	return hasRoutePath(call, node) && isFastifyReceiver(source, call)
}

func isTrpcProcedureChain(receiver *ast.Node) bool {
	for node := receiver; node != nil; {
		switch node.Kind {
		case ast.KindIdentifier:
			return trpcProcedureBase.MatchString(node.Text())
		case ast.KindPropertyAccessExpression:
			if node.Name().Text() == "procedure" {
				return true
			}
			node = node.Expression()
		case ast.KindCallExpression:
			arguments := callArguments(node)
			isInput := node.Expression().Kind == ast.KindPropertyAccessExpression && node.Expression().Name().Text() == "input"
			if isInput && len(arguments) > 0 && !isStringLike(arguments[0]) {
				return true
			}
			node = node.Expression()
		default:
			return false
		}
	}
	return false
}

// isTrpcResolver is isTrpcResolver of request-handlers.ts: `publicProcedure.input(schema).query(({ input, ctx }) =>
// ...)` answers a client request.
func isTrpcResolver(node *ast.Node) bool {
	call := node.Parent
	if call.Kind != ast.KindCallExpression || call.Expression().Kind != ast.KindPropertyAccessExpression {
		return false
	}
	arguments := callArguments(call)
	if len(arguments) == 0 || arguments[0] != node {
		return false
	}
	return trpcResolvers[call.Expression().Name().Text()] && isTrpcProcedureChain(call.Expression().Expression())
}

func hasTypedRequestParameter(node *ast.Node) bool {
	parameters := node.Parameters()
	if len(parameters) < 2 {
		return false
	}
	typeNode := parameters[0].Type()
	if typeNode == nil || typeNode.Kind != ast.KindTypeReference {
		return false
	}
	typeName := typeNode.AsTypeReferenceNode().TypeName
	return typeName.Kind == ast.KindIdentifier && typedRequestParameters[typeName.Text()]
}

// frameworkHandlerKind is frameworkHandlerKind of framework-request-handlers.ts: which of Koa, SvelteKit, Remix, h3 and
// AdonisJS registers `fn` as a request handler.
// TODO(port): lib/performance/request/framework-request-handlers.ts#frameworkHandlerKind — the five framework
// detectors (about 600 lines, with framework-handler-imports.ts and security/lexical-declaration.ts) are not ported, so
// a handler only those frameworks register is not recognised and ranks as it would without a request entry.
func frameworkHandlerKind(source *sourceCache, fn *ast.Node) string {
	return ""
}

func isFrameworkHandler(source *sourceCache, node *ast.Node) bool {
	return isNextRouteHandler(source, node) ||
		isPagesAPIHandler(source, node) ||
		isServerAction(source, node) ||
		isHonoHandler(source, node) ||
		isFastifyHandler(source, node) ||
		isTrpcResolver(node) ||
		hasTypedRequestParameter(node) ||
		frameworkHandlerKind(source, node) != ""
}

// computeIsRequestHandler is computeIsRequestHandler of request-handlers.ts.
func computeIsRequestHandler(source *sourceCache, node *ast.Node) bool {
	if node.Body() == nil {
		return false
	}
	if node.Kind == ast.KindMethodDeclaration {
		if modifiers := node.Modifiers(); modifiers != nil {
			for _, modifier := range modifiers.Nodes {
				if isRouteDecorator(source, modifier) {
					return true
				}
			}
		}
		return fastifyRouteOption(source, node) != "" || frameworkHandlerKind(source, node) != ""
	}
	parameters := node.Parameters()
	first, second := "", ""
	if len(parameters) > 0 {
		first = parameterName(parameters[0])
	}
	if len(parameters) > 1 {
		second = parameterName(parameters[1])
	}
	if first != "" && requestParameterPattern.MatchString(first) {
		if second != "" && responseParameterPattern.MatchString(second) {
			return true
		}
		if node.Kind == ast.KindFunctionDeclaration && hasNamedExportModifier(node) && node.Name() != nil &&
			httpVerbExports[node.Name().Text()] {
			return true
		}
	}
	return isFrameworkHandler(source, node)
}

// isRequestHandler is isRequestHandler of request-handlers.ts.
func isRequestHandler(source *sourceCache, node *ast.Node) bool {
	if !isFunctionLikeDeclaration(node) {
		return false
	}
	if cached, ok := source.handlers[node]; ok {
		return cached
	}
	result := computeIsRequestHandler(source, node)
	source.handlers[node] = result
	return result
}

// ----- fastify-receivers.ts -----

type fastifyBindings map[string]*ast.Node

// isDeclarationName is isDeclarationName of fastify-receivers.ts.
func isBindingDeclarationName(node *ast.Node) bool {
	parent := node.Parent
	if parent == nil || parent.Name() != node {
		return false
	}
	switch parent.Kind {
	case ast.KindVariableDeclaration, ast.KindBindingElement, ast.KindParameter, ast.KindImportClause,
		ast.KindImportSpecifier, ast.KindNamespaceImport, ast.KindImportEqualsDeclaration, ast.KindEnumDeclaration,
		ast.KindModuleDeclaration:
		return true
	}
	return ast.IsClassLike(parent) || ast.IsFunctionLike(parent)
}

// bindingsOf is bindingsOf of fastify-receivers.ts. A name declared in more than one scope is ambiguous without a
// checker; it is skipped rather than mistaken for a Fastify binding. An ambiguous name maps to nil.
func fastifyBindingsOf(source *sourceCache) fastifyBindings {
	if source.fastify == nil {
		source.fastify = collectFastifyBindings(source.file)
	}
	return source.fastify
}

func collectFastifyBindings(file *ast.SourceFile) fastifyBindings {
	{
		bindings := fastifyBindings{}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if node.Kind != ast.KindIdentifier || !isBindingDeclarationName(node) {
				return
			}
			if _, seen := bindings[node.Text()]; seen {
				bindings[node.Text()] = nil
			} else {
				bindings[node.Text()] = node
			}
		})
		return bindings
	}
}

func importedFastifyFactory(name *ast.Node) bool {
	binding := name.Parent
	if binding.Kind == ast.KindImportClause {
		specifier := binding.Parent.AsImportDeclaration().ModuleSpecifier
		return !binding.IsTypeOnly() && isStringLike(specifier) && specifier.Text() == "fastify"
	}
	if binding.Kind != ast.KindImportSpecifier || binding.IsTypeOnly() {
		return false
	}
	clause := binding.Parent.Parent
	specifier := clause.Parent.AsImportDeclaration().ModuleSpecifier
	imported := binding.AsImportSpecifier().PropertyName
	if imported == nil {
		imported = binding.Name()
	}
	return !clause.IsTypeOnly() && (imported.Text() == "default" || imported.Text() == "fastify") &&
		isStringLike(specifier) && specifier.Text() == "fastify"
}

func isFastifyRequire(expression *ast.Node, bindings fastifyBindings) bool {
	if expression.Kind != ast.KindCallExpression {
		return false
	}
	callee := expression.Expression()
	arguments := callArguments(expression)
	_, shadowed := bindings["require"]
	return isIdentifierNamed(callee, "require") && !shadowed && len(arguments) == 1 && isStringLike(arguments[0]) &&
		arguments[0].Text() == "fastify"
}

// constantInitializer is constantInitializer of fastify-receivers.ts; nil is undefined.
func constantInitializer(identifier *ast.Node, bindings fastifyBindings) *ast.Node {
	binding := bindings[identifier.Text()]
	if binding == nil {
		return nil
	}
	declaration := binding.Parent
	if declaration.Kind != ast.KindVariableDeclaration || declaration.Initializer() == nil ||
		declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	return skipOuterExpressions(declaration.Initializer())
}

func createsFastifyInstance(expression *ast.Node, bindings fastifyBindings) bool {
	if expression.Kind != ast.KindCallExpression {
		return false
	}
	factory := skipOuterExpressions(expression.Expression())
	if isFastifyRequire(factory, bindings) {
		return true
	}
	if factory.Kind != ast.KindIdentifier {
		return false
	}
	if binding := bindings[factory.Text()]; binding != nil && importedFastifyFactory(binding) {
		return true
	}
	initializer := constantInitializer(factory, bindings)
	return initializer != nil && isFastifyRequire(initializer, bindings)
}

// isProvenFastifyReceiver is isProvenFastifyReceiver of fastify-receivers.ts.
func isProvenFastifyReceiver(source *sourceCache, expression *ast.Node) bool {
	receiver := skipOuterExpressions(expression)
	if receiver.Kind != ast.KindIdentifier && receiver.Kind != ast.KindCallExpression {
		return false
	}
	bindings := fastifyBindingsOf(source)
	value := receiver
	if receiver.Kind == ast.KindIdentifier {
		value = constantInitializer(receiver, bindings)
	}
	if value == nil || value.Kind != ast.KindCallExpression {
		return false
	}
	method := skipOuterExpressions(value.Expression())
	if method.Kind == ast.KindPropertyAccessExpression && method.Name().Text() == "withTypeProvider" {
		// Fastify returns the same server. Calling through an alias could invoke a replacement method.
		return len(callArguments(value)) == 0 && value.Flags&ast.NodeFlagsOptionalChain == 0 &&
			createsFastifyInstance(skipOuterExpressions(method.Expression()), bindings)
	}
	return createsFastifyInstance(value, bindings)
}

// enclosingRequestHandler is `ts.findAncestor(node.parent, isRequestHandler)`.
func enclosingRequestHandler(source *sourceCache, node *ast.Node) *ast.Node {
	if node.Parent == nil {
		return nil
	}
	return tsx.FindAncestor(node.Parent, func(ancestor *ast.Node) bool { return isRequestHandler(source, ancestor) })
}
