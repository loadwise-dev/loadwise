// Port of lib/security/exposure/webhook-verification.ts.
// webhook-body-without-verification: a webhook route writes request-body data to a database before a visible
// signature check.
package exposureprototype

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreproject"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/exposuremass"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindingsexpress"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// WebhookVerificationNamespace is the `import * as` namespace of webhook-verification.ts (its `checks` export). The
// brief names it Namespace for every file of this package, so it is prefixed with the file stem. Registered in
// register.go.
var WebhookVerificationNamespace model.SecurityCheckModule

const webhookRuleId = "webhook-body-without-verification"

var parserMethods = map[string]bool{"json": true, "raw": true, "text": true, "urlencoded": true}
var storeWrites = map[string]bool{
	"create": true, "createMany": true, "delete": true, "deleteMany": true, "update": true, "updateMany": true, "upsert": true,
}
var stripeConstructors = map[string]bool{"*": true, "default": true, "Stripe": true}
var stripeVerifiers = map[string]bool{"constructEvent": true, "constructEventAsync": true}
var otherAppMethods = map[string]bool{
	"delete": true, "disable": true, "enable": true, "get": true, "head": true, "listen": true,
	"options": true, "patch": true, "put": true, "set": true,
}
var dynamicPath = jsre.MustCompile(`[:*?()+{}[\]\\]`, "")

func requestReference(node *ast.Node, request *ast.Node, context *model.SecurityRuleContext) bool {
	value := securitybindings.StripExpression(node)
	if value == nil || !ast.IsIdentifier(value) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(value)
	return symbol != nil && symbol.ValueDeclaration == request
}

// `req.headers`, or a `const` holding it: `const headers = req.headers` or `const { headers } = req`.
func requestHeaders(node *ast.Node, request *ast.Node, context *model.SecurityRuleContext) bool {
	value := securitybindings.StripExpression(node)
	if ast.IsPropertyAccessExpression(value) {
		return value.Name().Text() == "headers" && requestReference(value.Expression(), request, context)
	}
	if !ast.IsIdentifier(value) {
		return false
	}
	var binding *ast.Node
	if symbol := context.Checker.GetSymbolAtLocation(value); symbol != nil {
		binding = symbol.ValueDeclaration
	}
	if binding != nil && ast.IsBindingElement(binding) {
		element := binding.AsBindingElement()
		declaration := binding.Parent.Parent
		key := element.PropertyName
		if key == nil && ast.IsIdentifier(binding.Name()) {
			key = binding.Name()
		}
		if element.DotDotDotToken != nil || !ast.IsObjectBindingPattern(binding.Parent) || !ast.IsVariableDeclaration(declaration) ||
			declaration.Parent.Flags&ast.NodeFlagsConst == 0 || key == nil {
			return false
		}
		name, ok := coresyntaxast.StaticPropertyName(key, nil)
		return ok && name == "headers" && declaration.Initializer() != nil &&
			requestReference(declaration.Initializer(), request, context)
	}
	if binding == nil || !ast.IsVariableDeclaration(binding) || binding.Parent.Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	initializer := securitybindings.StripExpression(binding.Initializer())
	return initializer != nil && ast.IsPropertyAccessExpression(initializer) &&
		initializer.Name().Text() == "headers" &&
		requestReference(initializer.Expression(), request, context)
}

// The provider whose signature header this node reads from the request, if any; ok is false for undefined.
func signatureProviderRead(node *ast.Node, request *ast.Node, context *model.SecurityRuleContext) (string, bool) {
	if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(tsx.Unreparse(node.Expression())) {
		callee := tsx.Unreparse(node.Expression())
		name := astkit.Argument(node, 0)
		methodName := callee.Name().Text()
		if (methodName != "get" && methodName != "header") ||
			!requestReference(callee.Expression(), request, context) || name == nil {
			return "", false
		}
		text := coreproject.ConstantText(name, context.Checker)
		if text == nil {
			return "", false
		}
		return exposuremass.SignatureProvider(*text)
	}
	if !ast.IsPropertyAccessExpression(node) && !ast.IsElementAccessExpression(node) {
		return "", false
	}
	name := coreproject.MemberKeyText(node, context.Checker)
	if name == nil || !requestHeaders(node.Expression(), request, context) {
		return "", false
	}
	return exposuremass.SignatureProvider(*name)
}

func signatureRead(node *ast.Node, request *ast.Node, context *model.SecurityRuleContext) bool {
	_, found := signatureProviderRead(node, request, context)
	return found
}

// firstMatch returns the first value pick yields over the node and its descendants, not entering nested functions.
func firstMatch[Value any](node *ast.Node, pick func(current *ast.Node) (Value, bool)) (Value, bool) {
	var found Value
	if ast.IsFunctionLike(node) {
		return found, false
	}
	if value, ok := pick(node); ok {
		return value, true
	}
	matched := tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
		value, ok := firstMatch(child, pick)
		if ok {
			found = value
		}
		return ok
	})
	return found, matched
}

func webhookContains(node *ast.Node, accepts func(current *ast.Node) bool) bool {
	_, found := firstMatch(node, func(current *ast.Node) (struct{}, bool) { return struct{}{}, accepts(current) })
	return found
}

func parsingMiddleware(node *ast.Node, context *model.SecurityRuleContext) bool {
	value := securitybindings.StripExpression(node)
	if ast.IsArrayLiteralExpression(value) {
		for _, item := range value.AsArrayLiteralExpression().Elements.Nodes {
			if !parsingMiddleware(item, context) {
				return false
			}
		}
		return true
	}
	return injection.CreatedBy(value, func(factory *ast.Node) bool {
		if !ast.IsCallExpression(factory) {
			return false
		}
		binding := context.LibraryCall(factory)
		if binding == nil || binding.Module == nil ||
			(*binding.Module != "express" && *binding.Module != "body-parser") ||
			!parserMethods[injection.CalledExport(binding)] {
			return false
		}
		options := securitybindings.StripExpression(astkit.Argument(factory, 0))
		if options == nil {
			return true
		}
		if !ast.IsObjectLiteralExpression(options) {
			return false
		}
		for _, property := range options.Properties() {
			if ast.IsSpreadAssignment(property) {
				return false
			}
			name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil)
			if !ok || name == "verify" || name == "__proto__" {
				return false
			}
		}
		return true
	}, context.Checker, 0)
}

func normalizedPath(path string) string {
	return jskit.ToLowerCase(strings.TrimSuffix(path, "/"))
}

func earlierRegistrationKnown(call *ast.Node, method string, path string, context *model.SecurityRuleContext) bool {
	if otherAppMethods[method] {
		return true
	}
	if method != "use" && method != "all" && method != "post" {
		return false
	}
	arguments := tsx.Arguments(call)
	first := astkit.Argument(call, 0)
	mount, hasMount := "", false
	if first != nil && ast.IsStringLiteralLike(first) {
		mount, hasMount = normalizedPath(first.Text()), true
	}
	// Only disjoint literal registrations can be ignored.
	if hasMount && mount != "" && !dynamicPath.Test(mount) && !dynamicPath.Test(path) && path != mount &&
		(method != "use" || !strings.HasPrefix(path, mount+"/")) {
		return true
	}
	start := 0
	if hasMount {
		start = 1
	}
	if start > len(arguments) {
		start = len(arguments)
	}
	for _, candidate := range arguments[start:] {
		if !parsingMiddleware(candidate, context) {
			return false
		}
	}
	return true
}

func localAppBinding(node *ast.Node, scope *ast.Node) bool {
	if node == nil || !ast.IsVariableDeclaration(node) || !ast.IsIdentifier(node.Name()) ||
		node.Parent.Flags&ast.NodeFlagsConst == 0 || !ast.IsVariableStatement(node.Parent.Parent) {
		return false
	}
	return tsx.Parent(node.Parent.Parent) == scope && ast.GetCombinedModifierFlags(node)&ast.ModifierFlagsExport == 0
}

func mountedMiddlewareKnown(route *ast.Node, path string, context *model.SecurityRuleContext) bool {
	callee := tsx.Unreparse(route.Expression())
	routeParent := tsx.Parent(route)
	if !ast.IsPropertyAccessExpression(callee) || !ast.IsExpressionStatement(routeParent) {
		return false
	}
	scope := tsx.Parent(routeParent)
	if !ast.IsBlock(scope) && !ast.IsSourceFile(scope) {
		return false
	}
	factory := securitybindingsexpress.ExpressRouterFactory(callee.Expression(), context)
	// A Router can have parent middleware even when its local registrations all use plain parsers.
	if factory == nil || injection.CalledExport(context.LibraryCall(factory)) == "Router" || !localAppBinding(tsx.Parent(factory), scope) {
		return false
	}

	declarations := map[*ast.Node]bool{}
	appNames := map[string]bool{}
	// A closure can use an alias before its declaration in source order.
	for _, statement := range tsx.Statements(scope) {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if !localAppBinding(declaration, scope) ||
				securitybindingsexpress.ExpressRouterFactory(declaration.Name(), context) != factory {
				continue
			}
			declarations[declaration] = true
			appNames[declaration.Name().Text()] = true
		}
	}
	routePath := normalizedPath(path)
	var unknownUse func(node *ast.Node) bool
	unknownUse = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && appNames[node.Text()] {
			parent := tsx.Parent(node)
			var symbol *ast.Symbol
			if ast.IsShorthandPropertyAssignment(parent) {
				symbol = context.Checker.GetShorthandAssignmentValueSymbol(parent)
			} else {
				symbol = context.Checker.GetSymbolAtLocation(node)
			}
			target := symbol
			if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
				target = context.Checker.GetAliasedSymbol(symbol)
			}
			var declaration *ast.Node
			if target != nil {
				declaration = target.ValueDeclaration
			}
			if declaration != nil && ast.IsVariableDeclaration(declaration) && declarations[declaration] {
				if node == declaration.Name() {
					return false
				}
				if ast.IsVariableDeclaration(parent) && declarations[parent] && tsx.Unreparse(parent.Initializer()) == node {
					return false
				}
				if !ast.IsPropertyAccessExpression(parent) || tsx.Unreparse(parent.Expression()) != node {
					return true
				}
				call := tsx.Parent(parent)
				if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != parent ||
					!ast.IsExpressionStatement(tsx.Parent(call)) || tsx.Parent(tsx.Parent(call)) != scope {
					return true
				}
				if call.Pos() < route.Pos() && !earlierRegistrationKnown(call, parent.Name().Text(), routePath, context) {
					return true
				}
			}
		}
		return tsx.ForEachChildUntil(node, unknownUse)
	}
	return !tsx.ForEachChildUntil(scope, unknownUse)
}

func prismaWrite(call *ast.Node, context *model.SecurityRuleContext) bool {
	callee := securitybindings.StripExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !storeWrites[callee.Name().Text()] {
		return false
	}
	prismaModel := securitybindings.StripExpression(callee.Expression())
	return ast.IsPropertyAccessExpression(prismaModel) &&
		injection.CreatedBy(prismaModel.Expression(), func(factory *ast.Node) bool {
			binding := context.LibraryCall(factory)
			return ast.IsNewExpression(factory) && binding != nil && binding.Module != nil &&
				*binding.Module == "@prisma/client" && injection.CalledExport(binding) == "PrismaClient"
		}, context.Checker, 0)
}

func bodyTrace(expression *ast.Node, request *ast.Node, context *model.SecurityRuleContext) *model.Trace {
	trace := context.Taint.Trace(expression, model.SinkKindMassAssignment, nil)
	prefix := nodeText(request.Name()) + ".body"
	if trace != nil && (trace.Label == prefix || strings.HasPrefix(trace.Label, prefix+".") || strings.HasPrefix(trace.Label, prefix+"[")) {
		return trace
	}
	return nil
}

func stripeVerificationCall(call *ast.Node, context *model.SecurityRuleContext) bool {
	callee := securitybindings.StripExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !stripeVerifiers[callee.Name().Text()] {
		return false
	}
	receiver := securitybindings.StripExpression(callee.Expression())
	return ast.IsPropertyAccessExpression(receiver) && receiver.Name().Text() == "webhooks" &&
		injection.CreatedBy(receiver.Expression(), func(factory *ast.Node) bool {
			binding := context.LibraryCall(factory)
			return ast.IsNewExpression(factory) && binding != nil && binding.Module != nil &&
				*binding.Module == "stripe" && stripeConstructors[injection.CalledExport(binding)]
		}, context.Checker, 0)
}

func verifiesOrUsesRequest(call *ast.Node, request *ast.Node, context *model.SecurityRuleContext) bool {
	if signatureRead(call, request, context) {
		return false
	}
	// A genuine SDK call on a separate static sample cannot verify this request.
	payload := securitybindings.StripExpression(astkit.Argument(call, 0))
	if payload != nil && ast.IsStringLiteralLike(payload) && stripeVerificationCall(call, context) {
		return false
	}
	for _, argument := range tsx.Arguments(call) {
		if forwardsRequest(argument, request, context, map[*ast.Node]bool{}) {
			return true
		}
	}
	return false
}

// Whether an argument passes on the request, its headers, body data or a signature read from it, also when nested in
// an object such as a PayPal verify-webhook-signature payload or held in a local variable whose initializer does so.
func forwardsRequest(argument *ast.Node, request *ast.Node, context *model.SecurityRuleContext, visited map[*ast.Node]bool) bool {
	if bodyTrace(argument, request, context) != nil {
		return true
	}
	return webhookContains(argument, func(node *ast.Node) bool {
		if !ast.IsExpression(node) {
			return false
		}
		if requestReference(node, request, context) || signatureRead(node, request, context) {
			return true
		}
		if !ast.IsIdentifier(node) {
			return false
		}
		var binding *ast.Node
		if symbol := context.Checker.GetSymbolAtLocation(node); symbol != nil {
			binding = symbol.ValueDeclaration
		}
		// `const { headers } = req` forwards whatever its declaration's initializer holds.
		declaration := binding
		if binding != nil && ast.IsBindingElement(binding) {
			declaration = tsx.FindAncestor(binding, func(parent *ast.Node) bool { return ast.IsVariableDeclaration(parent) })
		}
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || visited[declaration] {
			return false
		}
		visited[declaration] = true
		initializer := declaration.Initializer()
		return (initializer != nil && forwardsRequest(initializer, request, context, visited)) ||
			bodyTrace(node, request, context) != nil
	})
}

func webhookVerificationCheck(route *ast.Node, context *model.SecurityRuleContext) {
	callee := securitybindings.StripExpression(route.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "post" {
		return
	}
	arguments := tsx.Arguments(route)
	if len(arguments) == 0 {
		return
	}
	path, handlers := tsx.Unreparse(arguments[0]), arguments[1:]
	var last *ast.Node
	if len(handlers) > 0 {
		last = securitybindings.StripExpression(handlers[len(handlers)-1])
	}
	if !ast.IsStringLiteralLike(path) || last == nil || !(ast.IsArrowFunction(last) || ast.IsFunctionExpression(last)) {
		return
	}
	parameters := tsx.Parameters(last)
	if len(parameters) == 0 {
		return
	}
	request := parameters[0]
	if !ast.IsIdentifier(request.Name()) || !ast.IsBlock(last.Body()) {
		return
	}
	provider, found := firstMatch(last.Body(), func(node *ast.Node) (string, bool) {
		return signatureProviderRead(node, request, context)
	})
	if !found || provider == "" {
		return
	}
	for _, candidate := range handlers[:len(handlers)-1] {
		if !parsingMiddleware(candidate, context) {
			return
		}
	}
	if !mountedMiddlewareKnown(route, path.Text(), context) {
		return
	}

	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		// The arguments of a call execute before the call itself.
		if tsx.ForEachChildUntil(node, visit) {
			return true
		}
		if !ast.IsCallExpression(node) {
			return false
		}
		// A verifier may be a provider SDK or project code. A prior call receiving the request, body, or signature
		// leaves verification unclassified.
		if !prismaWrite(node, context) {
			return verifiesOrUsesRequest(node, request, context)
		}
		var trace *model.Trace
		for _, argument := range tsx.Arguments(node) {
			if trace = bodyTrace(argument, request, context); trace != nil {
				break
			}
		}
		if trace == nil {
			return false
		}
		reason := "Confirm whether a parent router or upstream gateway verifies the signature before this handler."
		injection.ReportTraced(
			context,
			node,
			webhookRuleId,
			"This "+provider+" webhook writes request-body data to a database before a visible signature check. Verify the event before applying writes.",
			trace,
			&reason,
		)
		return true
	}
	visit(last.Body())
}
