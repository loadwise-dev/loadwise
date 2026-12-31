package taintpath

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Where request data enters a handler (design section 2.2). Every source is recognised from
// project-local syntax: decorators and type names through their import binding, handler shapes
// through call and parameter names.

func isRouteHandlerName(name string) bool {
	switch name {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
		return true
	}
	return false
}

func decoratorCall(decorator *ast.Node) *ast.Node {
	expression := decorator.AsDecorator().Expression
	if ast.IsCallExpression(expression) && ast.IsIdentifier(tsx.Unreparse(expression.Expression())) {
		return expression
	}
	return nil
}

// isParsingPipe: a same-named pipe of the project can return its input unchanged, so only the `@nestjs/common`
// export counts, under whatever local name it is imported.
func isParsingPipe(argument *ast.Node, typeChecker *checker.Checker) bool {
	node := argument
	if ast.IsNewExpression(argument) {
		node = tsx.Unreparse(argument.Expression())
	}
	binding := securitybindings.ImportedFrom(node, typeChecker)
	return binding != nil && binding.Module == "@nestjs/common" && binding.Exported != nil && isParsingPipeName(*binding.Exported)
}

// NestSource is nestSource: the parameter's NestJS source decorator, or undefined. A parsing pipe makes the value
// clean (null). The TS result is `ParameterSource | null | undefined`: decided is false for undefined (no Nest
// decorator applies), true with a nil source for null (a parsing pipe ruled the source out).
func NestSource(parameter *ast.Node, typeChecker *checker.Checker) (source *model.ParameterSource, decided bool) {
	for _, decorator := range parameter.Decorators() {
		call := decoratorCall(decorator)
		var binding *model.ModuleBinding
		if call != nil {
			binding = securitybindings.ImportedFrom(tsx.Unreparse(call.Expression()), typeChecker)
		}
		if call == nil || binding == nil || binding.Exported == nil || !isNestDecorator(binding.Module, *binding.Exported) {
			continue
		}
		arguments := callArguments(call)
		if slices.ContainsFunc(arguments, func(argument *ast.Node) bool { return isParsingPipe(argument, typeChecker) }) {
			return nil, true
		}
		exported := *binding.Exported
		firstText := ""
		if len(arguments) > 0 && ast.IsStringLiteralLike(arguments[0]) {
			firstText = nodeText(arguments[0])
		}
		label := "@" + exported + "(" + firstText + ") " + nodeText(parameter.Name())
		containers := sourceContainers()
		if exported == "Req" || exported == "Request" {
			return &model.ParameterSource{Container: containers.expressRequest, Label: label}, true
		}
		if exported == "UploadedFile" {
			return &model.ParameterSource{Container: containers.upload, Label: label}, true
		}
		if exported == "UploadedFiles" {
			return &model.ParameterSource{Container: &model.TaintContainer{Element: asField(containers.upload), Fields: fieldMap()}, Label: label}, true
		}
		named := len(arguments) > 0 && ast.IsStringLiteralLike(arguments[0])
		taint := model.TaintKindWhole
		if named {
			taint = model.TaintKindScalar
		}
		return &model.ParameterSource{Taint: taint, Label: label}, true
	}
	return nil, false
}

func typedSource(parameter *ast.Node, typeChecker *checker.Checker) *model.ParameterSource {
	declaredType := tsx.DeclaredType(parameter)
	if declaredType == nil || !ast.IsTypeReferenceNode(declaredType) || !ast.IsIdentifier(declaredType.AsTypeReferenceNode().TypeName) {
		return nil
	}
	binding := securitybindings.ImportedFrom(declaredType.AsTypeReferenceNode().TypeName, typeChecker)
	if binding == nil || binding.Exported == nil {
		return nil
	}
	exported := *binding.Exported
	containers := sourceContainers()
	var container *model.TaintContainer
	if oak := oakModule.Exec(binding.Module); oak != nil && exported == "Context" && oakGroup(oak) != "router" {
		container = containers.oakContext
	} else if oak != nil && exported == "RouterContext" && oakGroup(oak) != "context" {
		container = containers.oakRouterContext
	} else {
		container = typedRequest(binding.Module, exported)
	}
	if container == nil {
		return nil
	}
	return &model.ParameterSource{Container: container, Label: nodeText(parameter.Name())}
}

// oakGroup is `oak[1]`: "" when the group did not take part (undefined).
func oakGroup(match *jsre.Match) string {
	group, _ := match.Group(1)
	return group
}

// isRouteCallback: `router.get(path, handler)` or `app.use(handler)`. With `withPath`, the first argument must be a
// literal route path, so callbacks of unrelated `.get(key, (error, value) => ...)` APIs are not
// mistaken for handlers.
func isRouteCallback(fn *ast.Node, withPath bool) bool {
	call := tsx.Parent(fn)
	if !ast.IsCallExpression(call) || !slices.Contains(callArguments(call), fn) {
		return false
	}
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !isRouteMethod(callee.Name().Text()) {
		return false
	}
	route := callArguments(call)[0]
	return !withPath || (ast.IsStringLiteralLike(route) && strings.HasPrefix(route.Text(), "/"))
}

func isKoaResponseField(member string) bool {
	return member == "body" || member == "status" || member == "type"
}

func isKoaContextCall(member string) bool {
	return member == "redirect" || member == "throw" || member == "assert"
}

// isKoaContextUse: `ctx.request.x`, `ctx.body = x`, `ctx.status = n`, `ctx.redirect(...)` or `ctx.throw(...)`:
// a use only a Koa context has, unlike a canvas or bot context also called `ctx`.
// A nested function declaring its own `ctx` reads that binding instead; a closure over the
// parameter still counts.
func isKoaContextUse(node *ast.Node, context *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(node) || !ast.IsIdentifier(tsx.Unreparse(node.Expression())) {
		return false
	}
	receiver := tsx.Unreparse(node.Expression())
	if !ast.IsIdentifier(context.Name()) || receiver.Text() != context.Name().Text() {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(receiver)
	if symbol == nil || symbol.ValueDeclaration != context {
		return false
	}
	member := node.Name().Text()
	if member == "request" {
		return true
	}
	parent := node.Parent
	if isKoaResponseField(member) {
		return ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().Left == node && parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken
	}
	return isKoaContextCall(member) && ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == node
}

// isDetachedKoaMiddleware: a Koa middleware declared apart from its registration, as route modules export them:
// `(ctx)` or `(ctx, next)` whose body uses the context the way only Koa does.
func isDetachedKoaMiddleware(fn *ast.Node, typeChecker *checker.Checker) bool {
	parameters := tsx.Parameters(fn)
	if len(parameters) == 0 {
		return false
	}
	context := parameters[0]
	if !ast.IsIdentifier(context.Name()) || context.Name().Text() != "ctx" {
		return false
	}
	if len(parameters) > 2 {
		return false
	}
	if len(parameters) > 1 {
		next := parameters[1]
		if !(ast.IsIdentifier(next.Name()) && next.Name().Text() == "next") {
			return false
		}
	}
	body := fn.Body()
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		return isKoaContextUse(node, context, typeChecker) || tsx.ForEachChildUntil(node, visit)
	}
	return body != nil && visit(body) && isExportedOrRegistered(fn, typeChecker)
}

var commonJsExportTarget = jsre.MustCompile(`^(?:module\.exports(?:\.[\w$]+)?|exports\.[\w$]+)$`, "")

// isPublishedValue: `export default value`, `module.exports = value`, `exports.name = value`, a property of an
// exported object literal, or an argument of `app.use(value)` / `router.get(path, value)`.
func isPublishedValue(value *ast.Node) bool {
	parent := value.Parent
	if ast.IsExportAssignment(parent) {
		return true
	}
	if ast.IsBinaryExpression(parent) {
		binary := parent.AsBinaryExpression()
		return binary.Right == value &&
			binary.OperatorToken.Kind == ast.KindEqualsToken &&
			commonJsExportTarget.Test(nodeText(binary.Left))
	}
	if ast.IsPropertyAssignment(parent) && parent.Initializer() == value {
		return isPublishedValue(parent.Parent)
	}
	if ast.IsShorthandPropertyAssignment(parent) || ast.IsObjectLiteralExpression(parent) {
		return isPublishedValue(parent)
	}
	return isRouteCallback(value, false)
}

// publishesHandler: whether a reference to the handler's name exports or registers it in its own file.
func publishesHandler(reference *ast.Node, declaration *ast.Node, typeChecker *checker.Checker) bool {
	parent := reference.Parent
	if ast.IsExportSpecifier(parent) {
		propertyOrName := parent.AsExportSpecifier().PropertyName
		if propertyOrName == nil {
			propertyOrName = parent.Name()
		}
		if propertyOrName != reference || parent.Parent.Parent.AsExportDeclaration().ModuleSpecifier != nil {
			return false
		}
		exportedSymbol := ExportedLocal(reference, typeChecker)
		return exportedSymbol != nil && exportedSymbol.ValueDeclaration == declaration
	}
	var symbol *ast.Symbol
	if ast.IsShorthandPropertyAssignment(parent) {
		symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
	} else {
		symbol = typeChecker.GetSymbolAtLocation(reference)
	}
	if symbol == nil || symbol.ValueDeclaration != declaration {
		return false
	}
	if ast.IsShorthandPropertyAssignment(parent) {
		return isPublishedValue(parent)
	}
	return isPublishedValue(reference)
}

// isExportedOrRegistered: a detached middleware is an entry point only when its module exports it or registers it
// with Koa; a local helper that merely sets `ctx.body` is not.
func isExportedOrRegistered(fn *ast.Node, typeChecker *checker.Checker) bool {
	if exportedName(fn) != "" || isPublishedValue(fn) {
		return true
	}
	if ast.IsFunctionDeclaration(fn) && ast.GetCombinedModifierFlags(fn)&ast.ModifierFlagsDefault != 0 {
		return true
	}
	declaration := fn
	var name *ast.Node
	if ast.IsFunctionDeclaration(fn) {
		name = fn.Name()
	} else {
		declaration = tsx.Parent(fn)
		if ast.IsVariableDeclaration(declaration) {
			name = declaration.Name()
		}
	}
	if name == nil || !ast.IsIdentifier(name) {
		return false
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		return (ast.IsIdentifier(node) &&
			node != name &&
			node.Text() == name.Text() &&
			publishesHandler(node, declaration, typeChecker)) ||
			tsx.ForEachChildUntil(node, visit)
	}
	return visit(ast.GetSourceFileOfNode(fn).AsNode())
}

func isOakRouterHandler(fn *ast.Node, typeChecker *checker.Checker) bool {
	call := tsx.Parent(fn)
	if !isRouteCallback(fn, true) || !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression())) {
		return false
	}
	receiver := ast.SkipOuterExpressions(tsx.Unreparse(tsx.Unreparse(call.Expression()).Expression()), ast.OEKAll)
	constructor := receiver
	if ast.IsIdentifier(receiver) {
		constructor = sharedmisc.ConstInitializer(receiver, typeChecker)
	}
	if constructor == nil || !ast.IsNewExpression(constructor) {
		return false
	}
	target := ast.SkipOuterExpressions(tsx.Unreparse(constructor.Expression()), ast.OEKAll)
	namespace := ast.IsPropertyAccessExpression(target) && target.Name().Text() == "Router"
	bindingNode := target
	expectedExport := "Router"
	if namespace {
		bindingNode = tsx.Unreparse(target.Expression())
		expectedExport = "*"
	}
	binding := securitybindings.ImportedFrom(bindingNode, typeChecker)
	if binding == nil || binding.Exported == nil || *binding.Exported != expectedExport {
		return false
	}
	oak := oakModule.Exec(binding.Module)
	return oak != nil && oakGroup(oak) != "context"
}

// IsTrpcResolver is isTrpcResolver: `.query(({ input }) => ...)` or `.mutation(...)` on a chain that declared
// `.input(schema)`.
func IsTrpcResolver(fn *ast.Node) bool {
	call := tsx.Parent(fn)
	if !ast.IsCallExpression(call) {
		return false
	}
	arguments := callArguments(call)
	callee := tsx.Unreparse(call.Expression())
	if len(arguments) == 0 || arguments[0] != fn || !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	if method := callee.Name().Text(); method != "query" && method != "mutation" && method != "subscription" {
		return false
	}
	for node := tsx.Unreparse(callee.Expression()); ast.IsCallExpression(node); {
		access := tsx.Unreparse(node.Expression())
		if !ast.IsPropertyAccessExpression(access) {
			return false
		}
		if access.Name().Text() == "input" {
			return true
		}
		node = tsx.Unreparse(access.Expression())
	}
	return false
}

// exportedName is the exported name of a function, or "" (undefined).
func exportedName(fn *ast.Node) string {
	if ast.IsFunctionDeclaration(fn) {
		if ast.GetCombinedModifierFlags(fn)&ast.ModifierFlagsExport == 0 || fn.Name() == nil {
			return ""
		}
		return fn.Name().Text()
	}
	declaration := tsx.Parent(fn)
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return ""
	}
	statement := declaration.Parent.Parent
	if ast.IsVariableStatement(statement) && ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsExport != 0 {
		return declaration.Name().Text()
	}
	return ""
}

func isFormDataParameter(parameter *ast.Node) bool {
	declaredType := tsx.DeclaredType(parameter)
	return declaredType != nil &&
		ast.IsTypeReferenceNode(declaredType) &&
		ast.IsIdentifier(declaredType.AsTypeReferenceNode().TypeName) &&
		declaredType.AsTypeReferenceNode().TypeName.Text() == "FormData"
}

var nextRouteFile = jsre.MustCompile(`(?:^|[/\\])route\.[cm]?[jt]sx?$`, "")

func isNextRouteFile(fn *ast.Node) bool {
	return nextRouteFile.Test(ast.GetSourceFileOfNode(fn).FileName())
}

var nextPageFile = jsre.MustCompile(`(?:^|[/\\])app[/\\](?:.*[/\\])?(?:page|layout)\.[jt]sx?$`, "")

// isNextPageFunction: Next.js passes `params` and `searchParams` to the default export of an App Router page or layout,
// and to its `generateMetadata`.
func isNextPageFunction(fn *ast.Node, exported string) bool {
	return nextPageFile.Test(ast.GetSourceFileOfNode(fn).FileName()) &&
		(exported == "generateMetadata" || requestsources.IsDefaultExported(fn))
}

// IsNextPageParams is true for the `params` of a Next.js page: `props.params`, or `params` destructured from the props.
// Each value in it is one path segment, still percent-encoded, so it holds no `/`. A route handler's `params` are decoded.
func IsNextPageParams(source *ast.Node, typeChecker *checker.Checker) bool {
	var parameter *ast.Node
	if ast.IsPropertyAccessExpression(source) {
		if props := sharedmisc.UnwrapExpression(source.Expression()); source.Name().Text() == "params" && ast.IsIdentifier(props) {
			parameter = DeclarationOf(props, typeChecker)
		}
	} else if ast.IsBindingElement(source) {
		// `{ params: { slug } }` names `slug` as its source.
		outermost := source
		for ast.IsBindingElement(tsx.Parent(tsx.Parent(outermost))) {
			outermost = tsx.Parent(tsx.Parent(outermost))
		}
		if name := outermost.PropertyNameOrName(); ast.IsIdentifier(name) && name.Text() == "params" {
			parameter = tsx.Parent(tsx.Parent(outermost))
		}
	}
	if parameter == nil || !ast.IsParameterDeclaration(parameter) {
		return false
	}
	fn := tsx.Parent(parameter)
	exported := ""
	// A method named by an expression has no text to read.
	if name := fn.Name(); name != nil && ast.IsIdentifier(name) {
		exported = name.Text()
	}
	return isNextPageFunction(fn, exported)
}

var adonisControllerFile = jsre.MustCompile(`(?:^|[/\\])app[/\\]controllers[/\\]`, "")

const unroutableModifiers = ast.ModifierFlagsPrivate | ast.ModifierFlagsProtected | ast.ModifierFlagsStatic

// isRoutableMethod: Adonis routes `[Controller, 'method']` only to public instance methods (`keyof InstanceType`),
// so `#private`, `private`, `protected` and `static` helpers are never actions.
func isRoutableMethod(method *ast.Node) bool {
	return !ast.IsPrivateIdentifier(method.Name()) && ast.GetCombinedModifierFlags(method)&unroutableModifiers == 0
}

// isAdonisControllerAction: an untyped AdonisJS controller action: a method of a class under `app/controllers/` whose
// first parameter, unannotated or `any`, destructures `request` or `params` from the HTTP context.
func isAdonisControllerAction(parameter *ast.Node, fn *ast.Node) bool {
	declaredType := tsx.DeclaredType(parameter)
	untyped := declaredType == nil || declaredType.Kind == ast.KindAnyKeyword
	if !untyped || !ast.IsMethodDeclaration(fn) || !ast.IsClassLike(tsx.Parent(fn)) || !isRoutableMethod(fn) {
		return false
	}
	if !adonisControllerFile.Test(ast.GetSourceFileOfNode(fn).FileName()) || !ast.IsObjectBindingPattern(parameter.Name()) {
		return false
	}
	return slices.ContainsFunc(parameter.Name().Elements(), func(element *ast.Node) bool {
		key := element.AsBindingElement().PropertyName
		if key == nil {
			key = element.Name()
		}
		return ast.IsIdentifier(key) && (key.Text() == "request" || key.Text() == "params")
	})
}

// registeredHandlerRequest is the first parameter's model for handlers recognised by how they are registered.
func registeredHandlerRequest(fn *ast.Node, typeChecker *checker.Checker) *model.TaintContainer {
	containers := sourceContainers()
	if requestsources.IsHonoHandler(fn) {
		return containers.honoContext
	}
	if requestsources.IsFastifyHandler(fn) {
		return containers.fastifyRequest
	}
	if requestsources.IsPagesApiHandler(fn) {
		return containers.expressRequest
	}
	if isOakRouterHandler(fn, typeChecker) {
		return containers.oakRouterContext
	}
	return nil
}

func isH3WholeCall(helper string) bool {
	switch helper {
	case "readBody", "getQuery", "getRouterParams", "getHeaders", "readFormData", "readMultipartFormData":
		return true
	}
	return false
}

func isH3ScalarCall(helper string) bool {
	switch helper {
	case "getRouterParam", "getHeader", "getCookie", "readRawBody":
		return true
	}
	return false
}

// H3SourceCall is h3SourceCall: `getQuery(event)`, `readBody(event)` or `getRequestURL(event)` of h3, Nitro or Nuxt.
// nil when undefined.
func H3SourceCall(call *ast.Node, typeChecker *checker.Checker) *model.ParameterSource {
	helper, ok := h3Helper(call, typeChecker)
	if !ok {
		return nil
	}
	label := nodeText(call)
	if isH3WholeCall(helper) {
		return &model.ParameterSource{Taint: model.TaintKindWhole, Label: label}
	}
	if isH3ScalarCall(helper) {
		return &model.ParameterSource{Taint: model.TaintKindScalar, Label: label}
	}
	if helper == "getRequestURL" {
		container := *sourceContainers().requestUrl
		container.UrlTarget = true
		return &model.ParameterSource{Container: &container, Label: label}
	}
	return nil
}

var socketReceiverPattern = jsre.MustCompile(`(?:^|\.)(?:ws|wss|socket|io)$`, "i")

func isPrimitiveKeyword(kind ast.Kind) bool {
	return kind == ast.KindStringKeyword || kind == ast.KindNumberKeyword || kind == ast.KindBooleanKeyword
}

// isPrimitiveParent: a resolver's parent is the object its field belongs to, so a parent annotated as a primitive
// marks an ordinary two-argument function, not a resolver. parent is nil when undefined.
func isPrimitiveParent(parent *ast.Node) bool {
	if parent == nil {
		return false
	}
	declaredType := tsx.DeclaredType(parent)
	return declaredType != nil && isPrimitiveKeyword(declaredType.Kind)
}

var graphqlParentName = jsre.MustCompile(`^(?:_?parent|_?root|_?source|_)$`, "")

func isGraphqlResolverArgs(parameter *ast.Node, fn *ast.Node, index int) bool {
	parameters := tsx.Parameters(fn)
	if index != 1 || len(parameters) < 2 || len(parameters) > 4 {
		return false
	}
	if isPrimitiveParent(parameters[0]) {
		return false
	}
	first := parameters[0].Name()
	second := parameter.Name()
	firstText := ""
	if ast.IsIdentifier(first) {
		firstText = first.Text()
	}
	secondText := ""
	if ast.IsIdentifier(second) {
		secondText = second.Text()
	}
	return firstText != "" &&
		graphqlParentName.Test(firstText) &&
		(secondText == "args" || ast.IsObjectBindingPattern(second))
}

func socketSource(parameter *ast.Node, fn *ast.Node, index int) *model.ParameterSource {
	call := tsx.Parent(fn)
	if !ast.IsCallExpression(call) {
		return nil
	}
	arguments := callArguments(call)
	callee := tsx.Unreparse(call.Expression())
	if len(arguments) < 2 || arguments[1] != fn || !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	if callee.Name().Text() != "on" || !socketReceiverPattern.Test(nodeText(callee.Expression())) {
		return nil
	}
	event := arguments[0]
	if !ast.IsStringLiteralLike(event) {
		return nil
	}
	label := nodeText(parameter.Name())
	if event.Text() == "connection" {
		if index == 1 {
			return &model.ParameterSource{Container: sourceContainers().expressRequest, Label: label}
		}
		return nil
	}
	if index == 0 {
		return &model.ParameterSource{Taint: model.TaintKindWhole, Label: label}
	}
	return nil
}

func shapeSource(parameter *ast.Node, fn *ast.Node, typeChecker *checker.Checker, sinkKind model.SinkKind) *model.ParameterSource {
	parameters := tsx.Parameters(fn)
	index := slices.Index(parameters, parameter)
	name := ""
	if ast.IsIdentifier(parameter.Name()) {
		name = parameter.Name().Text()
	}
	containers := sourceContainers()
	if requestsources.IsServerAction(fn) {
		if isFormDataParameter(parameter) {
			return &model.ParameterSource{Container: containers.formData, Label: nodeText(parameter.Name())}
		}
		return &model.ParameterSource{Taint: model.TaintKindWhole, Label: nodeText(parameter.Name())}
	}
	exported := exportedName(fn)
	if index == 1 && exported != "" && isNextRouteFile(fn) && isRouteHandlerName(exported) {
		return &model.ParameterSource{Container: containers.nextRouteContext, Label: nodeText(parameter.Name())}
	}
	if socket := socketSource(parameter, fn, index); socket != nil {
		return socket
	}
	if isGraphqlResolverArgs(parameter, fn, index) {
		return &model.ParameterSource{Taint: model.TaintKindWhole, Label: nodeText(parameter.Name())}
	}
	if index != 0 {
		return nil
	}
	label := nodeText(parameter.Name())
	if registered := registeredHandlerRequest(fn, typeChecker); registered != nil {
		return &model.ParameterSource{Container: registered, Label: label}
	}
	secondName := ""
	if len(parameters) > 1 && ast.IsIdentifier(parameters[1].Name()) {
		secondName = parameters[1].Name().Text()
	}
	if (name == "req" || name == "request") && (secondName == "res" || secondName == "response" || secondName == "reply") {
		return &model.ParameterSource{Container: containers.expressRequest, Label: label}
	}
	if name == "ctx" && (isRouteCallback(fn, false) || isDetachedKoaMiddleware(fn, typeChecker)) {
		return &model.ParameterSource{Container: containers.koaContext, Label: label}
	}
	if len(parameters) >= 2 && isRouteCallback(fn, true) && name != "" {
		return &model.ParameterSource{Container: containers.expressRequest, Label: label}
	}
	if IsTrpcResolver(fn) {
		trpcLabel := "tRPC"
		if ast.IsIdentifier(parameter.Name()) {
			trpcLabel = label
		}
		return &model.ParameterSource{Container: containers.trpcOptions, Label: trpcLabel}
	}
	if exported != "" && isNextRouteFile(fn) && isRouteHandlerName(exported) {
		return &model.ParameterSource{Container: containers.webRequest, Label: label}
	}
	if isNextPageFunction(fn, exported) {
		return &model.ParameterSource{Container: containers.nextPageProps, Label: label}
	}
	if exported == "loader" || exported == "action" {
		return &model.ParameterSource{Container: containers.remixArguments, Label: label}
	}
	svelteKit := svelteKitHandler(fn, exported, typeChecker)
	if svelteKit == "server" {
		return &model.ParameterSource{Container: containers.svelteKitEvent, Label: label}
	}
	if svelteKit == "universal" && sinkKind != "" && isUniversalLoadSink(sinkKind) {
		return &model.ParameterSource{Container: containers.svelteKitLoadEvent, Label: label}
	}
	if isAdonisControllerAction(parameter, fn) {
		return &model.ParameterSource{Container: containers.adonisContext, Label: label}
	}
	return nil
}

// ParameterSource is parameterSource: for a parameter: { taint: 'whole' | 'scalar', label }, { container, label }, null
// when a pipe sanitises it, or undefined when it is not a request source. Some sources count only for the sink kind
// being traced; without one, only sources every rule shares count. sinkKind "" is the TS `undefined`. Result as in
// NestSource: decided is false for undefined, true with a nil source for null.
func ParameterSource(parameter *ast.Node, typeChecker *checker.Checker, sinkKind model.SinkKind) (source *model.ParameterSource, decided bool) {
	fn := parameter.Parent
	if !ast.IsFunctionLike(fn) {
		return nil, false
	}
	if nest, nestDecided := NestSource(parameter, typeChecker); nestDecided {
		return nest, true
	}
	if typed := typedSource(parameter, typeChecker); typed != nil {
		return typed, true
	}
	if shaped := shapeSource(parameter, fn, typeChecker, sinkKind); shaped != nil {
		return shaped, true
	}
	return nil, false
}

// RequestInputKind is what part of the request a traced value was read from, following CodeQL's request input kinds.
// A third party (a link the visitor clicks, a form another site submits) controls the URL, the query
// and route parameters and the body, but not the visitor's headers or cookies.
type RequestInputKind string

const (
	RequestInputKindParameter RequestInputKind = "parameter"
	RequestInputKindURL       RequestInputKind = "url"
	RequestInputKindBody      RequestInputKind = "body"
	RequestInputKindHeader    RequestInputKind = "header"
	RequestInputKindCookie    RequestInputKind = "cookie"
	RequestInputKindMessage   RequestInputKind = "message"
)

func isThirdPartyKind(kind RequestInputKind) bool {
	return kind == RequestInputKindParameter || kind == RequestInputKindURL || kind == RequestInputKindBody
}

// ownKind is `requestMemberKinds` read through Object.hasOwn: field, method and decorator names of the request models
// above, by the kind of input they read. `get` is absent: `req.get(name)` reads a header but `searchParams.get(name)`
// a parameter, so it only counts through the container read before it.
func ownKind(name string) (kind RequestInputKind, ok bool) {
	switch name {
	case "headers", "header", "getHeader", "getHeaders", "Headers", "HostParam", "host", "hostname", "ip", "ips", "protocol":
		return RequestInputKindHeader, true
	case "cookies", "signedCookies", "cookie", "getCookie", "state":
		return RequestInputKindCookie, true
	case "query", "queries", "querystring", "qs", "search", "searchParams", "params", "param", "input", "only", "except",
		"all", "getQuery", "getRouterParam", "getRouterParams", "Query", "Param", "Args":
		return RequestInputKindParameter, true
	case "url", "originalUrl", "path", "pathname", "href", "nextUrl", "completeUrl", "getRequestURL":
		return RequestInputKindURL, true
	case "body", "rawBody", "payload", "json", "text", "formData", "parseBody", "file", "files", "readBody", "readRawBody",
		"readFormData", "readMultipartFormData", "Body", "RawBody", "MessageBody", "UploadedFile", "UploadedFiles":
		return RequestInputKindBody, true
	}
	return "", false
}

// honoValidTarget is `honoValidTargets[name]`: Hono's `c.req.valid(target)` returns what the validator for that target
// parsed, so the target names the input; an unknown target leaves the kind unknown.
func honoValidTarget(name string) (input string, ok bool) {
	switch name {
	case "header":
		return "headers", true
	case "cookie":
		return "cookies", true
	case "query":
		return "query", true
	case "param":
		return "params", true
	case "json":
		return "json", true
	case "form":
		return "formData", true
	}
	return "", false
}

// validTargetName is `valid('header')` read as the name of the input it validated ("" for an unknown target), or ok
// false for another call.
func validTargetName(call *ast.Node) (name string, ok bool) {
	callee := ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "valid" {
		return "", false
	}
	var target *ast.Node
	if arguments := callArguments(call); len(arguments) > 0 {
		target = ast.SkipOuterExpressions(arguments[0], ast.OEKAll)
	}
	if target != nil && ast.IsStringLiteralLike(target) {
		if input, known := honoValidTarget(target.Text()); known {
			return input, true
		}
	}
	return "", true
}

// accessNames are the member and call names read from the request root down to `node`: `req.query.next` gives
// `query, next`, `c.req.header('x')` gives `req, header`, `getCookie(event, 'x')` gives `getCookie`.
func accessNames(node *ast.Node) []string {
	value := ast.SkipOuterExpressions(node, ast.OEKAll)
	if ast.IsPropertyAccessExpression(value) {
		return append(accessNames(tsx.Unreparse(value.Expression())), value.Name().Text())
	}
	if ast.IsElementAccessExpression(value) {
		key := ast.SkipOuterExpressions(tsx.Unreparse(value.AsElementAccessExpression().ArgumentExpression), ast.OEKAll)
		names := accessNames(tsx.Unreparse(value.Expression()))
		if ast.IsStringLiteralLike(key) {
			names = append(names, key.Text())
		}
		return names
	}
	if ast.IsCallExpression(value) {
		callee := ast.SkipOuterExpressions(tsx.Unreparse(value.Expression()), ast.OEKAll)
		if validated, isValid := validTargetName(value); isValid && ast.IsPropertyAccessExpression(callee) {
			return append(accessNames(tsx.Unreparse(callee.Expression())), validated)
		}
		if ast.IsIdentifier(callee) {
			return []string{callee.Text()}
		}
		return accessNames(callee)
	}
	return nil
}

// bindingNames: `const { query: { next } } = req`: the request member names above the bound value, outermost first.
func bindingNames(element *ast.Node) []string {
	var names []string
	current := element
	for ast.IsBindingElement(current) {
		key := current.AsBindingElement().PropertyName
		if key == nil {
			key = current.Name()
		}
		if ast.IsIdentifier(key) || ast.IsStringLiteralLike(key) {
			names = append([]string{key.Text()}, names...)
		}
		current = current.Parent.Parent
	}
	if ast.IsVariableDeclaration(current) && current.Initializer() != nil {
		return append(accessNames(tsx.Unreparse(current.Initializer())), names...)
	}
	return names
}

// A NestJS source is labelled with its decorator's exported name, whatever it is imported as.
var decoratorLabel = jsre.MustCompile(`^@(\w+)\(`, "")

// parameterKind is a whole parameter source: a NestJS decorator names its input; the others (a server action's form,
// GraphQL arguments, a socket message) carry what the client sent as the body.
func parameterKind(label string) RequestInputKind {
	if match := decoratorLabel.Exec(label); match != nil {
		name, _ := match.Group(1)
		if kind, ok := ownKind(name); ok {
			return kind
		}
	}
	return RequestInputKindBody
}

// parameterSourceKind: a socket event payload comes from a client that opened the app's own socket, usually after
// login; a link or a cross-site form cannot send one, so it is a `message`, not a `body`.
func parameterSourceKind(parameter *ast.Node, label string) RequestInputKind {
	fn := parameter.Parent
	if ast.IsFunctionLike(fn) {
		// 'taint' in socket: the socket payload source has a taint, the connection request a container.
		if socket := socketSource(parameter, fn, slices.Index(tsx.Parameters(fn), parameter)); socket != nil && socket.Taint != "" {
			return RequestInputKindMessage
		}
	}
	return parameterKind(label)
}

func sourceNames(source *ast.Node) (names []string, ok bool) {
	if ast.IsBindingElement(source) {
		return bindingNames(source), true
	}
	if ast.IsPropertyAccessExpression(source) || ast.IsElementAccessExpression(source) || ast.IsCallExpression(source) {
		return accessNames(source), true
	}
	return nil, false
}

// requestInputKind is the kind of request input a trace starts at, or ok false when its source is not one Loadwise
// can name. The first name with a known kind decides, so `req.query.headers` is a parameter.
func requestInputKind(trace *model.Trace) (kind RequestInputKind, ok bool) {
	classified, ok := classifiedSource(trace)
	return classified.kind, ok
}

// classifiedSourceResult is the `{ kind, whole }` classifiedSource returns.
type classifiedSourceResult struct {
	kind  RequestInputKind
	whole bool
}

// classifiedSource is the kind of a trace's source and whether the name that decided it is the last one read.
func classifiedSource(trace *model.Trace) (classifiedSourceResult, bool) {
	if trace.SourceKind != "request" {
		return classifiedSourceResult{}, false
	}
	source := trace.SourceNode
	if ast.IsParameterDeclaration(source) {
		return classifiedSourceResult{kind: parameterSourceKind(source, trace.Label)}, true
	}
	names, _ := sourceNames(source)
	index := slices.IndexFunc(names, func(name string) bool {
		_, known := ownKind(name)
		return known
	})
	if index < 0 {
		return classifiedSourceResult{}, false
	}
	kind, _ := ownKind(names[index])
	return classifiedSourceResult{kind: kind, whole: index == len(names)-1}, true
}

// IsRequestTarget is isRequestTarget: `req.url`, `req.originalUrl`, `ctx.path`: the request target itself. A browser
// always sends it as a path on the site it asked, so only a client that writes its own absolute-form request line,
// not a link, can make it name another host. trace supplies the TS TraceSource fields (label, sourceNode,
// sourceKind).
func IsRequestTarget(trace *model.Trace) bool {
	source, ok := classifiedSource(trace)
	return ok && source.kind == RequestInputKindURL && source.whole
}

// IsThirdPartyControllable is isThirdPartyControllable: the URL, a query or route parameter, or the body: what a link
// or a cross-site form can set.
func IsThirdPartyControllable(trace *model.Trace) bool {
	kind, ok := requestInputKind(trace)
	return ok && isThirdPartyKind(kind)
}
