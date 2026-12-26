// webhook-missing-idempotency-check for handlers whose route is not an `app.post('/webhook', fn)`
// call: NestJS controller methods, file-routed handlers (Next.js, Remix and React Router, SvelteKit,
// Nuxt) and AdonisJS controller actions named in `router.post('/webhooks/...', [Controller, 'method'])`.
package coreuncaught

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/authcryptoplaintext"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestforgeryupload"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestframework"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// WebhookHandler is the TS interface WebhookHandler.
type WebhookHandler struct {
	Handler model.FunctionWithBody
	Route   string
}

// FileRouteWebhook is a file-routed handler and the export that routes it, where a handler from another module is reported.
type FileRouteWebhook struct {
	WebhookHandler
	At *ast.Node
}

var webhookPath = jsre.MustCompile(`webhook`, "i")

const nestModule = "@nestjs/common"

// AdonisJS calls handle when a controller tuple names no method.
const adonisDefaultAction = "handle"

// Route segments that are not part of the URL: Next.js and SvelteKit (group) folders.
var groupSegment = jsre.MustCompile(`^\(.*\)$`, "")
var privateNextSegment = jsre.MustCompile(`(?:^|\/)_`, "")

// Remix also drops _layout pathless segments. A leading underscore stays in a SvelteKit URL.
var remixPathlessSegment = jsre.MustCompile(`^(?:\(.*\)|_.*)$`, "")

// The URL path of a file route, without the segments that never reach the URL.
func fileRoute(path string, pathlessSegment *jsre.Regexp) string {
	var segments []string
	for segment := range strings.SplitSeq(path, "/") {
		if !pathlessSegment.Test(segment) {
			segments = append(segments, segment)
		}
	}
	return requestframework.JoinPaths(segments...)
}

// The strings a string literal type or a union of them holds, such as a constant object's member.
func literalStrings(valueType *checker.Type) []string {
	members := []*checker.Type{valueType}
	if valueType.IsUnion() {
		members = valueType.Types()
	}
	var values []string
	for _, member := range members {
		if !member.IsStringLiteral() {
			return nil
		}
		values = append(values, member.AsLiteralType().Value().(string))
	}
	return values
}

func isAssignmentExpression(node *ast.Node) bool {
	return ast.IsBinaryExpression(node) && ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind)
}

func isMutatedArrayBinding(declaration *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(declaration.Name())
	if symbol == nil {
		return false
	}
	mutated := false
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if mutated {
			return
		}
		if ast.IsIdentifier(node) && typeChecker.GetSymbolAtLocation(node) == symbol {
			parent := tsx.Parent(node)
			if ast.IsElementAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == node {
				outer := tsx.Parent(parent)
				var operator ast.Kind
				if ast.IsPrefixUnaryExpression(outer) {
					operator = outer.AsPrefixUnaryExpression().Operator
				} else if ast.IsPostfixUnaryExpression(outer) {
					operator = outer.AsPostfixUnaryExpression().Operator
				}
				if (isAssignmentExpression(outer) && tsx.Unreparse(outer.AsBinaryExpression().Left) == parent) ||
					ast.IsDeleteExpression(outer) || operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken {
					mutated = true
					return
				}
			} else if ast.IsPropertyAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == node {
				outer := tsx.Parent(parent)
				switch parent.Name().Text() {
				case "push", "pop", "shift", "unshift", "splice", "sort", "reverse", "fill", "copyWithin":
					mutated = ast.IsCallExpression(outer) && tsx.Unreparse(outer.Expression()) == parent
				case "length":
					mutated = isAssignmentExpression(outer) && tsx.Unreparse(outer.AsBinaryExpression().Left) == parent
				}
				if mutated {
					return
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(ast.GetSourceFileOfNode(declaration).AsNode())
	return mutated
}

// The paths a Nest decorator argument names: a string, an array of strings, a constant holding them,
// or an expression whose type is a string literal. An unknown path is the empty string.
func nestPaths(node *ast.Node, typeChecker *checker.Checker) []string {
	type pathItem struct {
		expression  *ast.Node
		crossModule bool
	}
	pending := []pathItem{{expression: node}}
	visited := make(map[*ast.Node]bool)
	paths := []string{}
	for len(pending) != 0 {
		item := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		next := tsx.Unreparse(item.expression)
		if next == nil {
			paths = append(paths, "")
			continue
		}
		value := ast.SkipOuterExpressions(next, ast.OEKAll)
		if ast.IsSpreadElement(value) || visited[value] {
			paths = append(paths, "")
			continue
		}
		visited[value] = true
		if ast.IsStringLiteralLike(value) {
			paths = append(paths, value.Text())
			continue
		}
		if ast.IsArrayLiteralExpression(value) {
			// Imported arrays can otherwise be changed by another module before decorator evaluation.
			if item.crossModule && !collections.IsConstAssertion(next) {
				paths = append(paths, "")
				continue
			}
			elements := value.Elements()
			for i := len(elements) - 1; i >= 0; i-- {
				pending = append(pending, pathItem{elements[i], item.crossModule})
			}
			continue
		}
		var declaration *ast.Node
		if ast.IsIdentifier(value) {
			declaration = declarationOf(requestsql.ValueSymbol(value, typeChecker), typeChecker)
		}
		if declaration != nil && ast.IsVariableDeclaration(declaration) &&
			tsx.Parent(declaration).Flags&ast.NodeFlagsConst != 0 && declaration.Initializer() != nil &&
			!isMutatedArrayBinding(declaration, typeChecker) {
			pending = append(pending, pathItem{
				expression:  declaration.Initializer(),
				crossModule: item.crossModule || ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(value),
			})
		} else if values := literalStrings(typeChecker.GetTypeAtLocation(value)); values != nil {
			paths = append(paths, values...)
		} else {
			paths = append(paths, "")
		}
	}
	return paths
}

// @Post('stripe'), @Controller(['webhooks', 'hooks']) and @Controller({ path: 'webhooks' }).
// Nil when the decorator is absent.
func nestDecoratorPaths(node *ast.Node, decoratorName string, typeChecker *checker.Checker) []string {
	if node.Modifiers() == nil {
		return nil
	}
	for _, modifier := range node.Modifiers().Nodes {
		if !ast.IsDecorator(modifier) {
			continue
		}
		decorator := tsx.Unreparse(modifier.Expression())
		if !ast.IsCallExpression(decorator) {
			continue
		}
		binding := securitybindings.ImportedFrom(tsx.Unreparse(decorator.Expression()), typeChecker)
		if binding == nil || binding.Module != nestModule || binding.Exported == nil || *binding.Exported != decoratorName {
			continue
		}
		argument := astkit.Argument(decorator, 0)
		if argument != nil {
			argument = ast.SkipOuterExpressions(argument, ast.OEKAll)
		}
		if argument == nil || !ast.IsObjectLiteralExpression(argument) {
			return nestPaths(argument, typeChecker)
		}
		path, unknown := coresyntaxast.EffectiveProperty(argument, "path", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
		if path != nil && !unknown {
			if ast.IsPropertyAssignment(path) {
				return nestPaths(path.Initializer(), typeChecker)
			}
			if ast.IsShorthandPropertyAssignment(path) {
				return nestPaths(path.Name(), typeChecker)
			}
		}
		return []string{""}
	}
	return nil
}

// A Nest controller or method mapped to several paths is a webhook when any joined path names one.
func nestWebhook(function model.FunctionWithBody, typeChecker *checker.Checker, prefix string) *WebhookHandler {
	if !ast.IsMethodDeclaration(function) || !ast.IsClassDeclaration(tsx.Parent(function)) {
		return nil
	}
	methodPaths := nestDecoratorPaths(function, "Post", typeChecker)
	if methodPaths == nil {
		return nil
	}
	for _, controllerPath := range nestDecoratorPaths(tsx.Parent(function), "Controller", typeChecker) {
		for _, methodPath := range methodPaths {
			route := requestframework.JoinPaths(prefix, controllerPath, methodPath)
			if webhookPath.Test(route) {
				return &WebhookHandler{Handler: function, Route: route}
			}
		}
	}
	return nil
}

func MountedNestWebhooks(controller *ast.Node, prefix string, checker *checker.Checker) []WebhookHandler {
	webhooks := []WebhookHandler{}
	for _, member := range controller.Members() {
		if !coresyntaxast.IsFunctionWithBody(member) || nestWebhook(member, checker, "") != nil {
			continue
		}
		if mounted := nestWebhook(member, checker, prefix); mounted != nil {
			webhooks = append(webhooks, *mounted)
		}
	}
	return webhooks
}

// The declaration a name stands for, through an import or export alias.
func declarationOf(symbol *ast.Symbol, typeChecker *checker.Checker) *ast.Node {
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil {
		return nil
	}
	return symbol.ValueDeclaration
}

// Nuxt's defineEventHandler, auto-imported or imported under another name.
func isEventHandlerFactory(callee *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(callee) {
		return false
	}
	eventHandlerFactories := map[string]bool{"defineEventHandler": true, "eventHandler": true}
	binding := securitybindings.ImportedFrom(callee, typeChecker)
	if binding == nil {
		return eventHandlerFactories[callee.Text()] && isOnlyAmbient(callee, typeChecker)
	}
	switch binding.Module {
	case "h3", "nitropack", "nitropack/runtime", "#imports":
		return binding.Exported != nil && eventHandlerFactories[*binding.Exported]
	}
	return false
}

// isOnlyAmbient reports whether the project itself gives the name no implementation.
func isOnlyAmbient(name *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol == nil {
		return true
	}
	for _, declaration := range symbol.Declarations {
		if !ast.GetSourceFileOfNode(declaration).IsDeclarationFile && !(ast.IsFunctionDeclaration(declaration) && declaration.Body() == nil) {
			return false
		}
	}
	return true
}

func isMutatedHandlerObject(declaration *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	initializer := tsx.Unreparse(declaration.Initializer())
	if initializer == nil || !ast.IsObjectLiteralExpression(ast.SkipOuterExpressions(initializer, ast.OEKAll)) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(declaration.Name())
	if symbol == nil {
		return false
	}
	mutated := false
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if mutated {
			return
		}
		if ast.IsIdentifier(node) && typeChecker.GetSymbolAtLocation(node) == symbol && replacesHandlerThrough(node) {
			mutated = true
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(ast.GetSourceFileOfNode(declaration).AsNode())
	return mutated
}

// replacesHandlerThrough reports whether this use of an object writes its `handler`, or may through Object.assign.
func replacesHandlerThrough(reference *ast.Node) bool {
	parent := tsx.Parent(reference)
	if (ast.IsPropertyAccessExpression(parent) || ast.IsElementAccessExpression(parent)) && tsx.Unreparse(parent.Expression()) == reference {
		if name, _ := coresyntaxast.StaticMemberName(parent); name != "handler" {
			return false
		}
		outer := tsx.Parent(parent)
		return (isAssignmentExpression(outer) && tsx.Unreparse(outer.AsBinaryExpression().Left) == parent) || ast.IsDeleteExpression(outer)
	}
	if !ast.IsCallExpression(parent) || astkit.Argument(parent, 0) != reference {
		return false
	}
	callee := ast.SkipOuterExpressions(tsx.Unreparse(parent.Expression()), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	receiver := tsx.Unreparse(callee.Expression())
	return ast.IsIdentifier(receiver) && receiver.Text() == "Object" && callee.Name().Text() == "assign"
}

func handlerTarget(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if ast.IsVariableDeclaration(node) {
		parent := tsx.Parent(node)
		if !ast.IsVariableDeclarationList(parent) || parent.Flags&ast.NodeFlagsConst == 0 || isMutatedHandlerObject(node, typeChecker) {
			return nil
		}
		return tsx.Unreparse(node.Initializer())
	}
	if ast.IsPropertyAssignment(node) {
		return tsx.Unreparse(node.Initializer())
	}
	if ast.IsExportSpecifier(node) {
		return declarationOf(typeChecker.GetSymbolAtLocation(node.Name()), typeChecker)
	}
	if ast.IsShorthandPropertyAssignment(node) {
		return declarationOf(typeChecker.GetShorthandAssignmentValueSymbol(node), typeChecker)
	}
	value := ast.SkipOuterExpressions(node, ast.OEKAll)
	if ast.IsIdentifier(value) {
		return declarationOf(typeChecker.GetSymbolAtLocation(value), typeChecker)
	}
	if ast.IsObjectLiteralExpression(value) {
		handler, unknown := coresyntaxast.EffectiveProperty(value, "handler", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
		if unknown {
			return nil
		}
		return handler
	}
	if !ast.IsCallExpression(value) || !isEventHandlerFactory(tsx.Unreparse(value.Expression()), typeChecker) {
		return nil
	}
	return astkit.Argument(value, 0)
}

// Follow route exports, supported factory options and their aliases until the handler or a cycle.
func handlerFunction(node *ast.Node, typeChecker *checker.Checker) model.FunctionWithBody {
	visited := make(map[*ast.Node]bool)
	for node != nil && !visited[node] {
		if coresyntaxast.IsFunctionWithBody(node) {
			return node
		}
		visited[node] = true
		node = handlerTarget(node, typeChecker)
	}
	return nil
}

// export { handler as POST } and export { POST } from './stripe', by exported name.
func exportSpecifiers(source *ast.SourceFile, names map[string]bool) []requestforgeryupload.RouteHandler {
	var handlers []requestforgeryupload.RouteHandler
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsExportDeclaration(statement) {
			continue
		}
		declaration := statement.AsExportDeclaration()
		clause := declaration.ExportClause
		if declaration.IsTypeOnly || clause == nil || !ast.IsNamedExports(clause) {
			continue
		}
		for _, specifier := range clause.Elements() {
			if !specifier.AsExportSpecifier().IsTypeOnly && names[specifier.Name().Text()] {
				handlers = append(handlers, requestforgeryupload.RouteHandler{At: specifier.Name(), Handler: specifier})
			}
		}
	}
	return handlers
}

func routeExports(source *ast.SourceFile, names map[string]bool) []requestforgeryupload.RouteHandler {
	return append(requestforgeryupload.NamedExports(source, names), exportSpecifiers(source, names)...)
}

func defaultRouteExports(source *ast.SourceFile) []requestforgeryupload.RouteHandler {
	return append(requestforgeryupload.DefaultExport(source), exportSpecifiers(source, map[string]bool{"default": true})...)
}

// Handlers of a file whose route, given by its location, names a webhook.
func FileRouteWebhooks(source *ast.SourceFile, checker *checker.Checker) []FileRouteWebhook {
	path := authcryptoplaintext.ScopedPath(rule.ProgramOfChecker(checker).FS, source)
	type fileExports struct {
		route    string
		exported []requestforgeryupload.RouteHandler
	}
	var routes []fileExports
	postExport := map[string]bool{"POST": true}
	if next := requestforgeryupload.NextRoute.Exec(path); next != nil && !privateNextSegment.Test(next.Groups[1]) {
		routes = append(routes, fileExports{fileRoute(next.Groups[1], groupSegment), routeExports(source, postExport)})
	}
	if pages := requestforgeryupload.NextPagesApi.Exec(path); pages != nil {
		routes = append(routes, fileExports{requestframework.JoinPaths("api", pages.Groups[1]), defaultRouteExports(source)})
	}
	if remix := requestforgeryupload.RemixRoute.Exec(path); remix != nil {
		route := fileRoute(strings.ReplaceAll(remix.Groups[1], ".", "/"), remixPathlessSegment)
		routes = append(routes, fileExports{route, routeExports(source, map[string]bool{"action": true})})
	}
	if endpoint := requestforgeryupload.SvelteKitEndpoint.Exec(path); endpoint != nil {
		routes = append(routes, fileExports{fileRoute(endpoint.Groups[1], groupSegment), routeExports(source, postExport)})
	}
	if nuxt := requestforgeryupload.NuxtRoute.Exec(path); nuxt != nil && (nuxt.Groups[2] == "" || nuxt.Groups[2] == "post") {
		routes = append(routes, fileExports{requestframework.JoinPaths(nuxt.Groups[1]), defaultRouteExports(source)})
	}
	webhooks := []FileRouteWebhook{}
	for _, route := range routes {
		if !webhookPath.Test(route.route) {
			continue
		}
		for _, exported := range route.exported {
			if function := handlerFunction(exported.Handler, checker); function != nil {
				webhooks = append(webhooks, FileRouteWebhook{
					WebhookHandler: WebhookHandler{Handler: function, Route: route.route},
					At:             exported.At,
				})
			}
		}
	}
	return webhooks
}

func enclosingFunction(node *ast.Node) model.FunctionWithBody {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if ast.IsFunctionLike(current) {
			if coresyntaxast.IsFunctionWithBody(current) {
				return current
			}
			return nil
		}
	}
	return nil
}

// EnclosingWebhookHandler returns the Nest webhook handler whose own body (not a nested callback) holds call.
func EnclosingWebhookHandler(call *ast.Node, checker *checker.Checker) *WebhookHandler {
	function := enclosingFunction(call)
	if function == nil {
		return nil
	}
	return nestWebhook(function, checker, "")
}

// () => import('#controllers/webhooks_controller'), the lazy controller form AdonisJS generates,
// inline or through const WebhooksController = () => import(...).
func lazyImport(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	target := node
	if ast.IsIdentifier(target) {
		symbol := typeChecker.GetSymbolAtLocation(target)
		if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsVariableDeclaration(symbol.ValueDeclaration) || symbol.ValueDeclaration.Initializer() == nil {
			return nil
		}
		target = ast.SkipOuterExpressions(tsx.Unreparse(symbol.ValueDeclaration.Initializer()), ast.OEKAll)
	}
	if !ast.IsArrowFunction(target) || len(tsx.Parameters(target)) > 0 || ast.IsBlock(tsx.Unreparse(target.Body())) {
		return nil
	}
	body := ast.SkipOuterExpressions(tsx.Unreparse(target.Body()), ast.OEKAll)
	if ast.IsCallExpression(body) && tsx.Unreparse(body.Expression()).Kind == ast.KindImportKeyword {
		return body
	}
	return nil
}

// export default class WebhooksController {} in the module a lazy import loads.
func defaultExportedClass(module *ast.Node) *ast.Node {
	if module == nil || !ast.IsSourceFile(module) {
		return nil
	}
	for _, statement := range tsx.Statements(module) {
		if ast.IsClassDeclaration(statement) && ast.HasSyntacticModifier(statement, ast.ModifierFlagsDefault) {
			return statement
		}
	}
	return nil
}

func controllerClass(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	controller := ast.SkipOuterExpressions(node, ast.OEKAll)
	if imported := lazyImport(controller, typeChecker); imported != nil {
		specifier := astkit.Argument(imported, 0)
		if specifier == nil {
			return nil
		}
		symbol := typeChecker.GetSymbolAtLocation(specifier)
		if symbol == nil {
			return nil
		}
		return defaultExportedClass(symbol.ValueDeclaration)
	}
	declaration := declarationOf(typeChecker.GetTypeAtLocation(controller).Symbol(), typeChecker)
	if declaration != nil && ast.IsClassDeclaration(declaration) {
		return declaration
	}
	return nil
}

// ControllerAction returns the controller method of an AdonisJS route tuple: [WebhooksController, 'stripe'].
func ControllerAction(handler *ast.Node, checker *checker.Checker) model.FunctionWithBody {
	if handler == nil {
		return nil
	}
	tuple := ast.SkipOuterExpressions(handler, ast.OEKAll)
	if !ast.IsArrayLiteralExpression(tuple) || len(tuple.Elements()) == 0 || len(tuple.Elements()) > 2 {
		return nil
	}
	controller := tsx.Unreparse(tuple.Elements()[0])
	methodName := adonisDefaultAction
	if len(tuple.Elements()) == 2 {
		method := tsx.Unreparse(tuple.Elements()[1])
		if !ast.IsStringLiteralLike(method) {
			return nil
		}
		methodName = method.Text()
	}
	if methodName == "" || ast.IsSpreadElement(controller) {
		return nil
	}
	class := controllerClass(controller, checker)
	if class == nil {
		return nil
	}
	for _, member := range class.Members() {
		if ast.IsMethodDeclaration(member) && (ast.IsIdentifier(member.Name()) || ast.IsStringLiteral(member.Name())) && member.Name().Text() == methodName {
			if coresyntaxast.IsFunctionWithBody(member) {
				return member
			}
			return nil
		}
	}
	return nil
}

func ReportWebhookInsert(node *ast.Node, route string, context *rule.Context) {
	context.Report(
		node,
		"webhook-missing-idempotency-check",
		"Webhook route `"+route+"` inserts a row without a visible atomic event-id guard. Concurrent deliveries can both pass a lookup. Enforce a unique event ID and handle duplicate events before applying the effect.",
		"The check may live in middleware or the insert may be keyed by the event id through a unique index; confirm before changing.",
		nil,
	)
}
