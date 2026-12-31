// Shared by the rules that only matter when the work happens for a request: which function is a
// request handler, and whether a value ends up in its response.
package requestsources

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/request"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	routeDecorators = jskit.SetOf("Get", "Post", "Put", "Patch", "Delete", "All", "Head", "Options", "Query", "Mutation",
		"ResolveField")
	httpVerbExports   = jskit.SetOf("GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS")
	requestParameter  = jsre.MustCompile(`^_?req(?:uest)?$`, "")
	responseParameter = jsre.MustCompile(`^(?:_?(?:res|response|reply)|h)$`, "")
	responseReceiver  = jskit.SetOf("res", "response", "reply", "ctx", "c", "NextResponse", "Response")
	responseMethods   = jskit.SetOf("json", "send", "jsonp", "text", "html")
	// `exportToExcel(res, rows)`, `buildPdf(rows)`: a file generated from the rows is the response,
	// sized by the rows.
	exportHelperName = jsre.MustCompile(
		`^(?:export|generate|build|create|make|write|render|send|stream)\w*(?:excel|xlsx|csv|pdf|workbook|spreadsheet)`, "i")
	// `app/**/route.ts` (App Router) and `pages/api/**` (Pages Router) are handler files by location
	// alone.
	nextRouteFile        = jsre.MustCompile(`(?:^|[/\\])app[/\\](?:.*[/\\])?route\.[cm]?[jt]sx?$`, "")
	nextPagesAPIFile     = jsre.MustCompile(`(?:^|[/\\])pages[/\\]api[/\\].+\.[cm]?[jt]sx?$`, "")
	honoModule           = jsre.MustCompile(`^@?hono(?:[/-]|$)`, "")
	fastifyModule        = jsre.MustCompile(`^(?:fastify|@fastify\/|fastify-)`, "")
	routeMethods         = jskit.SetOf("get", "post", "put", "patch", "delete", "all", "head", "options", "on", "route")
	legacyFastifyOptions = jskit.SetOf("handler", "preHandler", "onRequest", "preValidation", "preParsing")
	fastifyRequestHooks  = jskit.SetOf("onRequest", "preParsing", "preValidation", "preHandler", "preSerialization", "onError",
		"onSend", "onResponse", "onTimeout", "onRequestAbort")
	fastifyResponseTransforms = jskit.SetOf("preSerialization", "onSend")
	fastifyHooksWithoutReply  = jskit.SetOf("onError", "onResponse", "onTimeout", "onRequestAbort")
	typedRequestParameters    = jskit.SetOf("FastifyRequest", "NextApiRequest")
	honoContextMembers        = jskit.SetOf("req", "json", "text", "html")
	trpcResolvers             = jskit.SetOf("query", "mutation", "subscription")
	trpcProcedureBase         = jsre.MustCompile(`procedure$`, "i")
	// Reading these off a result takes one element or a count, so the full list never reaches the
	// response.
	narrowingMembers = jskit.SetOf("length", "slice", "splice", "at", "find", "findIndex", "some", "every")
	// Scalar result metadata drivers return next to the rows (pg, mysql2, Sequelize's findAndCountAll).
	queryMetadataFields = jskit.SetOf("rowCount", "affectedRows", "changedRows", "insertId", "command", "oid", "count",
		"fields")
	sizePreservingMethods = jskit.SetOf("map", "filter", "sort", "toSorted", "reverse", "flatMap")
	userScopedFields      = jskit.SetOf("userId", "UserId", "user_id", "email", "ownerId", "owner_id", "accountId",
		"memberId")
)

const (
	useServerDirective = "use server"
	honoContextName    = "c"
	maxAliasDepth      = 3
	// The two answers of responseCallUse besides undefined (the empty string here).
	responseWrapped = "wrapped"
	responseSent    = "sent"
)

const USER_SCOPED_REASON = "The query is scoped to a single user or owner; verify the per-user list cannot grow unbounded."

// The TypeScript keeps these in module-level WeakMaps. The functions have no context to hang a per-file or per-scan
// key on, so they are pure memos keyed by the node or file (same key, same value).
var (
	nestRouteImports      rule.Memo[*ast.SourceFile, *nestImports]
	importedModulesByFile rule.Memo[*ast.SourceFile, []string]
	requestHandlerCache   rule.Memo[*ast.Node, bool]
)

type nestImports struct {
	aliases    map[string]bool
	namespaces map[string]bool
}

func isFallbackOperator(kind ast.Kind) bool {
	return kind == ast.KindBarBarToken || kind == ast.KindQuestionQuestionToken ||
		kind == ast.KindAmpersandAmpersandToken
}

func isTransparentKind(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindParenthesizedExpression, ast.KindAwaitExpression, ast.KindAsExpression, ast.KindNonNullExpression,
		ast.KindSatisfiesExpression, ast.KindObjectLiteralExpression, ast.KindPropertyAssignment,
		ast.KindShorthandPropertyAssignment, ast.KindArrayLiteralExpression, ast.KindSpreadElement,
		ast.KindSpreadAssignment:
		return true
	}
	return false
}

func isStringLike(node *ast.Node) bool {
	return node != nil && ast.IsStringLiteralLike(node)
}

func isIdentifierNamed(node *ast.Node, name string) bool {
	return node != nil && node.Kind == ast.KindIdentifier && node.Text() == name
}

// Kinds that can be handlers: unlike signatures and function types, these can carry a body.
func IsFunctionLikeDeclaration(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindFunctionDeclaration, ast.KindMethodDeclaration, ast.KindGetAccessor, ast.KindSetAccessor,
		ast.KindConstructor, ast.KindFunctionExpression, ast.KindArrowFunction:
		return true
	}
	return false
}

func nestBindings(file *ast.SourceFile) *nestImports {
	return nestRouteImports.Get(file, func() *nestImports {
		aliases := map[string]bool{}
		namespaces := map[string]bool{}
		for _, statement := range tsx.Statements(file.AsNode()) {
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
			var bindings *ast.Node
			if declaration.ImportClause != nil {
				bindings = declaration.ImportClause.AsImportClause().NamedBindings
			}
			if (declaration.ImportClause != nil && declaration.ImportClause.IsTypeOnly()) || bindings == nil {
				continue
			}
			if bindings.Kind == ast.KindNamespaceImport {
				namespaces[bindings.Name().Text()] = true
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
					aliases[item.Name().Text()] = true
				}
			}
		}
		return &nestImports{aliases: aliases, namespaces: namespaces}
	})
}

func isRouteDecorator(modifier *ast.Node) bool {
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
	imports := nestBindings(declaration.Parent.AsSourceFile())
	if callee.Kind == ast.KindIdentifier {
		return imports.aliases[callee.Text()]
	}
	return callee.Kind == ast.KindPropertyAccessExpression &&
		callee.Expression().Kind == ast.KindIdentifier &&
		imports.namespaces[callee.Expression().Text()] &&
		routeDecorators[callee.Name().Text()]
}

// ParameterName returns false where the TypeScript returns undefined: no parameter, or a destructured one.
func ParameterName(parameter *ast.Node) (string, bool) {
	if parameter != nil && parameter.Name().Kind == ast.KindIdentifier {
		return parameter.Name().Text(), true
	}
	return "", false
}

func isExported(node *ast.Node) bool {
	return tsx.HasModifier(node, ast.KindExportKeyword)
}

func requiredModule(expression *ast.Node) (string, bool) {
	if expression.Kind != ast.KindCallExpression {
		return "", false
	}
	isRequire := isIdentifierNamed(expression.Expression(), "require")
	if !isRequire {
		return requiredModule(expression.Expression())
	}
	arguments := tsx.Arguments(expression)
	if len(arguments) > 0 && isStringLike(arguments[0]) {
		return arguments[0].Text(), true
	}
	return "", false
}

func requiredModules(variableStatement *ast.Node) []string {
	var modules []string
	declarations := variableStatement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations
	for _, declaration := range declarations.Nodes {
		initializer := tsx.Unreparse(declaration.Initializer())
		if initializer == nil {
			continue
		}
		if module, found := requiredModule(initializer); found && module != "" {
			modules = append(modules, module)
		}
	}
	return modules
}

// Top-level `import ... from 'x'` and `const x = require('x')`, which are visible without installed
// packages.
func importedModules(sourceFile *ast.SourceFile) []string {
	return importedModulesByFile.Get(sourceFile, func() []string {
		var modules []string
		for _, statement := range tsx.Statements(sourceFile.AsNode()) {
			if statement.Kind == ast.KindImportDeclaration &&
				isStringLike(statement.AsImportDeclaration().ModuleSpecifier) {
				modules = append(modules, statement.AsImportDeclaration().ModuleSpecifier.Text())
			} else if statement.Kind == ast.KindVariableStatement {
				modules = append(modules, requiredModules(statement)...)
			}
		}
		return modules
	})
}

func importsModule(node *ast.Node, modulePattern *jsre.Regexp) bool {
	for _, module := range importedModules(ast.GetSourceFileOfNode(node)) {
		if modulePattern.Test(module) {
			return true
		}
	}
	return false
}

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

func includesDirective(directives []string, wanted string) bool {
	for _, directive := range directives {
		if directive == wanted {
			return true
		}
	}
	return false
}

// IsDefaultExported: `export default` before the function, or on its name elsewhere in the file.
func IsDefaultExported(node *ast.Node) bool {
	if isExported(node) && tsx.HasModifier(node, ast.KindDefaultKeyword) {
		return true
	}
	parent := tsx.Parent(node)
	if parent.Kind == ast.KindExportAssignment {
		return true
	}
	var name *ast.Node
	if node.Kind == ast.KindFunctionDeclaration {
		name = node.Name()
	} else if parent.Kind == ast.KindVariableDeclaration {
		name = parent.Name()
	}
	if name == nil || name.Kind != ast.KindIdentifier {
		return false
	}
	for _, statement := range tsx.Statements(ast.GetSourceFileOfNode(node).AsNode()) {
		if statement.Kind != ast.KindExportAssignment {
			continue
		}
		exported := tsx.Unreparse(statement.Expression())
		if exported.Kind == ast.KindIdentifier && exported.Text() == name.Text() {
			return true
		}
	}
	return false
}

// The name `fn` is exported under: `export function GET() {}` or `export const GET = () => {}`.
// The second result is false where the TypeScript returns undefined.
func exportedName(fn *ast.Node) (string, bool) {
	if fn.Kind == ast.KindFunctionDeclaration {
		if request.HasNamedExportModifier(fn) && fn.Name() != nil {
			return fn.Name().Text(), true
		}
		return "", false
	}
	declaration := tsx.Parent(fn)
	if declaration.Kind != ast.KindVariableDeclaration || declaration.Name().Kind != ast.KindIdentifier {
		return "", false
	}
	statement := declaration.Parent.Parent
	if statement.Kind == ast.KindVariableStatement && isExported(statement) {
		return declaration.Name().Text(), true
	}
	return "", false
}

func IsNextRouteHandler(node *ast.Node) bool {
	exported, found := exportedName(node)
	return nextRouteFile.Test(ast.GetSourceFileOfNode(node).FileName()) && found && httpVerbExports[exported]
}

func IsPagesApiHandler(node *ast.Node) bool {
	return IsFunctionLikeDeclaration(node) &&
		nextPagesAPIFile.Test(ast.GetSourceFileOfNode(node).FileName()) &&
		len(tsx.Parameters(node)) > 0 &&
		IsDefaultExported(node)
}

// An exported async function of a file that starts with 'use server', or a function whose own body
// starts with it.
func IsServerAction(node *ast.Node) bool {
	if !IsFunctionLikeDeclaration(node) {
		return false
	}
	body := node.Body()
	if body != nil && body.Kind == ast.KindBlock &&
		includesDirective(directivePrologue(tsx.Statements(body)), useServerDirective) {
		return true
	}
	if !tsx.HasModifier(node, ast.KindAsyncKeyword) {
		return false
	}
	fileIsServerOnly := includesDirective(
		directivePrologue(tsx.Statements(ast.GetSourceFileOfNode(node).AsNode())), useServerDirective)
	if !fileIsServerOnly {
		return false
	}
	if _, found := exportedName(node); found {
		return true
	}
	return IsDefaultExported(node)
}

// routeCall returns nil where the TypeScript returns undefined.
func routeCall(fn *ast.Node) model.MethodCall {
	call := tsx.Parent(fn)
	if !coresyntaxast.IsMemberCall(call) {
		return nil
	}
	takesFunction := false
	for _, argument := range tsx.Arguments(call) {
		if argument == fn {
			takesFunction = true
			break
		}
	}
	if !takesFunction {
		return nil
	}
	name := call.Expression().Name().Text()
	if routeMethods[name] || name == "use" {
		return call
	}
	return nil
}

func hasRoutePath(call *ast.Node, fn *ast.Node) bool {
	arguments := tsx.Arguments(call)
	index := -1
	for position, argument := range arguments {
		if argument == fn {
			index = position
			break
		}
	}
	// `slice(0, -1)` keeps all but the last argument when `fn` is not among them.
	end := index
	if end < 0 {
		end = max(len(arguments)+end, 0)
	}
	for _, argument := range arguments[:end] {
		if isStringLike(argument) && (strings.HasPrefix(argument.Text(), "/") || strings.HasPrefix(argument.Text(), "*")) {
			return true
		}
	}
	return false
}

func usesHonoContext(fn *ast.Node, contextName string) bool {
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		if node.Kind == ast.KindPropertyAccessExpression &&
			isIdentifierNamed(node.Expression(), contextName) &&
			honoContextMembers[node.Name().Text()] {
			found = true
		} else {
			tsx.ForEachChild(node, visit)
		}
	}
	if fn.Body() != nil {
		visit(fn.Body())
	}
	return found
}

// `app.get('/x', (c) => ...)` and `app.use(async (c, next) => ...)` where the callback reads or
// answers through `c`.
func IsHonoHandler(node *ast.Node) bool {
	if !IsFunctionLikeDeclaration(node) {
		return false
	}
	call := routeCall(node)
	parameters := tsx.Parameters(node)
	var contextName string
	if len(parameters) > 0 {
		contextName, _ = ParameterName(parameters[0])
	}
	if call == nil || contextName == "" {
		return false
	}
	isMiddleware := call.Expression().Name().Text() == "use"
	if !isMiddleware && !hasRoutePath(call, node) {
		return false
	}
	looksLikeHono := importsModule(node, honoModule) || contextName == honoContextName
	return looksLikeHono && usesHonoContext(node, contextName)
}

// fastifyRouteOption returns "" where the TypeScript returns undefined.
func fastifyRouteOption(node *ast.Node) string {
	value := tsx.Parent(node)
	if node.Kind == ast.KindMethodDeclaration {
		value = node
	}
	array := value.Kind == ast.KindArrayLiteralExpression
	if array {
		value = tsx.Parent(value)
	}
	property := value
	if property.Kind != ast.KindPropertyAssignment && property.Kind != ast.KindMethodDeclaration {
		return ""
	}
	propertyName := property.Name()
	if propertyName.Kind != ast.KindIdentifier && !isStringLike(propertyName) {
		return ""
	}
	if !fastifyRequestHooks[propertyName.Text()] && (array || propertyName.Text() != "handler") {
		return ""
	}
	options := tsx.Parent(property)
	if options.Kind != ast.KindObjectLiteralExpression {
		return ""
	}
	call := tsx.Parent(options)
	if call == nil || !coresyntaxast.IsMemberCall(call) {
		return ""
	}
	if !routeMethods[call.Expression().Name().Text()] {
		return ""
	}
	name := propertyName.Text()
	// New hook shapes need actual receiver evidence. The old route shapes keep their existing coverage.
	var fastify bool
	if array || !legacyFastifyOptions[name] {
		fastify = request.IsProvenFastifyReceiver(call.Expression().Expression())
	} else {
		fastify = isFastifyReceiver(call)
	}
	if fastify {
		return name
	}
	return ""
}

func isFastifyReceiver(call model.MethodCall) bool {
	receiver := call.Expression().Expression()
	return importsModule(call, fastifyModule) || isIdentifierNamed(receiver, "fastify")
}

// fastifyHook returns "" where the TypeScript returns undefined.
func fastifyHook(node *ast.Node) string {
	call := tsx.Parent(node)
	if !coresyntaxast.IsMemberCall(call) || call.Expression().Name().Text() != "addHook" {
		return ""
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return ""
	}
	name := arguments[0]
	var callback *ast.Node
	if len(arguments) > 1 {
		callback = arguments[1]
	}
	if isStringLike(name) && fastifyRequestHooks[name.Text()] && callback == node &&
		request.IsProvenFastifyReceiver(call.Expression().Expression()) {
		return name.Text()
	}
	return ""
}

func IsFastifyHandler(node *ast.Node) bool {
	if !IsFunctionLikeDeclaration(node) {
		return false
	}
	if fastifyRouteOption(node) != "" || fastifyHook(node) != "" {
		return true
	}
	call := routeCall(node)
	if call == nil || len(tsx.Parameters(node)) == 0 || call.Expression().Name().Text() == "use" {
		return false
	}
	return hasRoutePath(call, node) && isFastifyReceiver(call)
}

func isTrpcProcedureChain(receiver *ast.Node) bool {
	for node := receiver; node != nil; {
		if node.Kind == ast.KindIdentifier {
			return trpcProcedureBase.Test(node.Text())
		}
		if node.Kind == ast.KindPropertyAccessExpression {
			if node.Name().Text() == "procedure" {
				return true
			}
			node = node.Expression()
		} else if node.Kind == ast.KindCallExpression {
			arguments := tsx.Arguments(node)
			isInput := node.Expression().Kind == ast.KindPropertyAccessExpression &&
				node.Expression().Name().Text() == "input"
			if isInput && len(arguments) > 0 && !isStringLike(arguments[0]) {
				return true
			}
			node = node.Expression()
		} else {
			return false
		}
	}
	return false
}

// `publicProcedure.input(schema).query(({ input, ctx }) => ...)`: the resolver answers a client
// request.
func isTrpcResolver(node *ast.Node) bool {
	call := tsx.Parent(node)
	if call.Kind != ast.KindCallExpression {
		return false
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 || arguments[0] != node || call.Expression().Kind != ast.KindPropertyAccessExpression {
		return false
	}
	return trpcResolvers[call.Expression().Name().Text()] && isTrpcProcedureChain(call.Expression().Expression())
}

func hasTypedRequestParameter(node *ast.Node) bool {
	parameters := tsx.Parameters(node)
	if len(parameters) <= 1 {
		return false
	}
	typeNode := tsx.DeclaredType(parameters[0])
	return typeNode != nil &&
		typeNode.Kind == ast.KindTypeReference &&
		typeNode.AsTypeReferenceNode().TypeName.Kind == ast.KindIdentifier &&
		typedRequestParameters[typeNode.AsTypeReferenceNode().TypeName.Text()]
}

func isFrameworkHandler(node *ast.Node) bool {
	return IsNextRouteHandler(node) ||
		IsPagesApiHandler(node) ||
		IsServerAction(node) ||
		IsHonoHandler(node) ||
		IsFastifyHandler(node) ||
		isTrpcResolver(node) ||
		hasTypedRequestParameter(node) ||
		request.FrameworkHandlerKind(node) != ""
}

func computeIsRequestHandler(node *ast.Node) bool {
	if node.Body() == nil {
		return false
	}
	if node.Kind == ast.KindMethodDeclaration {
		if modifiers := node.Modifiers(); modifiers != nil && slices.ContainsFunc(modifiers.Nodes, isRouteDecorator) {
			return true
		}
		return fastifyRouteOption(node) != "" || request.FrameworkHandlerKind(node) != ""
	}
	parameters := tsx.Parameters(node)
	var first, second string
	if len(parameters) > 0 {
		first, _ = ParameterName(parameters[0])
	}
	if len(parameters) > 1 {
		second, _ = ParameterName(parameters[1])
	}
	if first != "" && requestParameter.Test(first) {
		if second != "" && responseParameter.Test(second) {
			return true
		}
		if node.Kind == ast.KindFunctionDeclaration &&
			request.HasNamedExportModifier(node) &&
			node.Name() != nil &&
			httpVerbExports[node.Name().Text()] {
			return true
		}
	}
	return isFrameworkHandler(node)
}

func IsRequestHandler(node *ast.Node) bool {
	if !IsFunctionLikeDeclaration(node) {
		return false
	}
	return requestHandlerCache.Get(node, func() bool { return computeIsRequestHandler(node) })
}

// EnclosingRequestHandler returns nil when no ancestor is a request handler.
func EnclosingRequestHandler(node *ast.Node) model.RequestHandlerFunction {
	return tsx.FindAncestor(tsx.Parent(node), IsRequestHandler)
}

func isResponseCall(call *ast.Node) bool {
	callee := call.Expression()
	if callee.Kind != ast.KindPropertyAccessExpression || !responseMethods[callee.Name().Text()] {
		return false
	}
	receiver := ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll)
	for receiver.Kind == ast.KindCallExpression && receiver.Expression().Kind == ast.KindPropertyAccessExpression {
		receiver = ast.SkipOuterExpressions(receiver.Expression().Expression(), ast.OEKAll)
	}
	return receiver.Kind == ast.KindIdentifier && responseReceiver[receiver.Text()]
}

func isExportHelperCall(call *ast.Node) bool {
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	name := callee
	if callee.Kind == ast.KindPropertyAccessExpression {
		name = callee.Name()
	}
	return name.Kind == ast.KindIdentifier && exportHelperName.Test(name.Text())
}

func IdentifiersNamed(root *ast.Node, name string, declaration *ast.Node) []*ast.Node {
	var found []*ast.Node
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node.Kind == ast.KindIdentifier && node.Text() == name && node != declaration {
			found = append(found, node)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(root)
	return found
}

func passesResponseValue(parent *ast.Node, value *ast.Node) bool {
	if isTransparentKind(parent) {
		return true
	}
	if parent.Kind == ast.KindConditionalExpression {
		return parent.AsConditionalExpression().Condition != value
	}
	if parent.Kind != ast.KindBinaryExpression {
		return false
	}
	binary := parent.AsBinaryExpression()
	return binary.Left == value || isFallbackOperator(binary.OperatorToken.Kind)
}

func returnsFromHandler(parent *ast.Node, value *ast.Node, handler model.RequestHandlerFunction) bool {
	if parent.Kind == ast.KindReturnStatement {
		return tsx.FindAncestor(parent, ast.IsFunctionLike) == handler
	}
	return parent.Kind == ast.KindArrowFunction && parent.Body() == value && parent == handler
}

func ReachesResponse(value *ast.Node, handler model.RequestHandlerFunction) bool {
	fastify := fastifyRouteOption(handler)
	if fastify == "" {
		fastify = fastifyHook(handler)
	}
	if fastify != "" && fastifyHooksWithoutReply[fastify] {
		return false
	}
	// Ordinary hooks continue the lifecycle on return. Only payload hooks forward a returned value.
	// Koa ignores what a middleware returns: it answers with `ctx.body`.
	sendsReturnValue := (fastify == "" || fastify == "handler" || fastifyResponseTransforms[fastify]) &&
		request.FrameworkHandlerKind(handler) != request.FrameworkHandlerKindKoa
	return followsResponse(value, handler, sendsReturnValue, 0)
}

// responseCallUse returns "" where the TypeScript returns undefined.
func responseCallUse(call *ast.Node, value *ast.Node, handler model.RequestHandlerFunction) string {
	if request.IsFrameworkResponseCall(call) {
		arguments := tsx.Arguments(call)
		if len(arguments) > 0 && arguments[0] == value {
			return responseWrapped
		}
		return ""
	}
	// A sender that runs inside a closure the handler never invokes does not send this value.
	direct := tsx.FindAncestor(call, ast.IsFunctionLike) == handler
	if request.IsH3SendCall(call, value) {
		if direct {
			return responseSent
		}
		return ""
	}
	hasValue := false
	for _, argument := range tsx.Arguments(call) {
		if argument == value {
			hasValue = true
			break
		}
	}
	if hasValue && (isResponseCall(call) || (direct && request.IsAdonisResponseCall(call, handler)) ||
		isExportHelperCall(call)) {
		return responseSent
	}
	return ""
}

// True when `value` is returned from `handler` or passed to a response call, possibly after being
// wrapped in an object or array, mapped, or stored in a local that is then returned. Stops at
// nested callbacks.
func followsResponse(value *ast.Node, handler model.RequestHandlerFunction, sendsReturnValue bool, depth int) bool {
	next := value
	for tsx.Parent(next) != nil {
		current := next
		parent := tsx.Parent(current)
		next = parent
		if returnsFromHandler(parent, current, handler) {
			return sendsReturnValue
		}
		if ast.IsFunctionLike(parent) {
			return false
		}
		if parent.Kind == ast.KindBinaryExpression && request.IsKoaBodyWrite(parent, current, handler) {
			return true
		}
		if passesResponseValue(parent, current) {
			continue
		}
		if parent.Kind == ast.KindCallExpression {
			response := responseCallUse(parent, current, handler)
			if response == responseWrapped {
				continue
			}
			return response == responseSent
		}
		if parent.Kind == ast.KindPropertyAccessExpression && parent.Expression() == current {
			call := tsx.Parent(parent)
			isMethodCall := call.Kind == ast.KindCallExpression && call.Expression() == parent
			if isMethodCall && sizePreservingMethods[parent.Name().Text()] {
				next = call
				continue
			}
			if isMethodCall || narrowingMembers[parent.Name().Text()] {
				return false
			}
			continue
		}
		if parent.Kind == ast.KindVariableDeclaration && tsx.Unreparse(parent.Initializer()) == current {
			if depth >= maxAliasDepth {
				return false
			}
			return anyAliasReachesResponse(parent.Name(), handler, sendsReturnValue, depth)
		}
		return false
	}
	return false
}

// anyAliasReachesResponse reports whether a local the value is bound to is used in the response.
func anyAliasReachesResponse(name *ast.Node, handler model.RequestHandlerFunction, sendsReturnValue bool, depth int) bool {
	for _, alias := range boundAliases(name) {
		if usesReachResponse(alias, handler, sendsReturnValue, depth) {
			return true
		}
	}
	return false
}

// The locals that carry the value on: the name itself, or the fields of `const { rows } = result`
// as `result.rows` would. Array patterns pick single elements and metadata fields are scalars, so they
// narrow the value.
func boundAliases(name *ast.Node) []*ast.Node {
	if name.Kind == ast.KindIdentifier {
		return []*ast.Node{name}
	}
	if name.Kind != ast.KindObjectBindingPattern {
		return nil
	}
	var aliases []*ast.Node
	for _, element := range name.AsBindingPattern().Elements.Nodes {
		property := element.AsBindingElement().PropertyName
		if property == nil {
			property = element.Name()
		}
		if element.Name().Kind != ast.KindIdentifier || property.Kind != ast.KindIdentifier {
			continue
		}
		if narrowingMembers[property.Text()] || queryMetadataFields[property.Text()] {
			continue
		}
		aliases = append(aliases, element.Name())
	}
	return aliases
}

// A same-named local in a nested scope, a binding in another branch, or an object key names
// something other than the alias.
func namesBinding(use *ast.Node, scope *ast.Node) bool {
	parent := tsx.Parent(use)
	if parent.Kind == ast.KindPropertyAssignment && parent.Name() == use {
		return false
	}
	return securitybindings.BindingScopeOf(use) == scope
}

func usesReachResponse(declaredName *ast.Node, handler model.RequestHandlerFunction, sendsReturnValue bool, depth int) bool {
	scope := securitybindings.BindingScopeOf(declaredName)
	if scope == nil {
		return false
	}
	for _, use := range IdentifiersNamed(handler.Body(), declaredName.Text(), declaredName) {
		if namesBinding(use, scope) && followsResponse(use, handler, sendsReturnValue, depth+1) {
			return true
		}
	}
	return false
}

func IsUserScopedQuery(call *ast.Node) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return false
	}
	options := ast.SkipOuterExpressions(arguments[0], ast.OEKAll)
	if options.Kind != ast.KindObjectLiteralExpression {
		return false
	}
	var where *ast.Node
	for _, property := range options.Properties() {
		if property.Kind == ast.KindPropertyAssignment && property.Name().Kind == ast.KindIdentifier &&
			property.Name().Text() == "where" {
			where = property
			break
		}
	}
	if where == nil {
		return false
	}
	whereLiteral := ast.SkipOuterExpressions(where.Initializer(), ast.OEKAll)
	if whereLiteral.Kind != ast.KindObjectLiteralExpression {
		return false
	}
	for _, property := range whereLiteral.Properties() {
		isNamed := (property.Kind == ast.KindPropertyAssignment || property.Kind == ast.KindShorthandPropertyAssignment) &&
			property.Name().Kind == ast.KindIdentifier
		if isNamed && userScopedFields[property.Name().Text()] {
			return true
		}
	}
	return false
}
