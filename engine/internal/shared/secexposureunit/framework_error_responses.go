// Port of lib/security/exposure/framework-error-responses.ts.
// error-stack-in-response and database-error-in-response through framework response helpers: Hono
// context writers, SvelteKit and Remix/React Router `json`/`data`/`error`, h3 `createError` and
// handler results, and values returned from Next server actions.
package secexposureunit

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/exposurecors"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var honoWriters = []string{"json", "text", "html", "body"}

const svelteKitModule = "@sveltejs/kit"

var remixModule = jsre.MustCompile(`^(?:@remix-run\/(?:node|cloudflare|deno|server-runtime)|react-router)$`, "")
var remixResponders = []string{"json", "data"}
var h3Modules = []string{"h3", "nitropack", "nitropack/runtime", "#imports"}
var h3HandlerFactories = []string{"defineEventHandler", "eventHandler"}

// Nuxt auto-imports h3 helpers inside `server/`, so they carry no import there.
var nuxtServerFile = jsre.MustCompile(`(?:^|[\\/])server[\\/]`, "")

// Nuxt writes global declarations for its auto-imports under `.nuxt/`.
var nuxtGeneratedFile = jsre.MustCompile(`(?:^|\/)\.nuxt\/`, "")

const maxPayloadDepth = 6

func checkResponse(body *ast.Node, status *ast.Node, context *model.SecurityRuleContext) {
	if body == nil {
		return
	}
	checkDatabase := exposurecors.IsServerErrorOrUnset(status)
	exposurecors.CheckBody(body, context)
	if checkDatabase {
		exposurecors.CheckDatabaseBody(body, context, false)
	}
	checkScalarInitializers(body, checkDatabase, context)
}

// checkResolvedScalar's node is a ShorthandPropertyAssignment or an Identifier; nil is undefined.
func checkResolvedScalar(node *ast.Node, origin *ast.Node, checkDatabase bool, seen map[*ast.Node]bool, context *model.SecurityRuleContext) *ast.Node {
	if exposurecors.IsSuppressedPayloadNode(origin, context) {
		return nil
	}
	id := node
	if ast.IsShorthandPropertyAssignment(node) {
		id = node.Name()
	}
	resolved := localConst(id, context)
	if resolved == id || seen[resolved] {
		return nil
	}
	seen[resolved] = true
	if !secexposure.UnderNonProductionGuard(node) {
		exposurecors.CheckStackReads(resolved, context)
		if checkDatabase {
			exposurecors.CheckDatabaseBody(resolved, context, false)
		}
	}
	return resolved
}

func isInsideAssignmentTarget(node *ast.Node) bool {
	current := node
	for tsx.Parent(current) != nil {
		parent := tsx.Parent(current)
		if ast.IsParenthesizedExpression(parent) ||
			ast.IsArrayLiteralExpression(parent) ||
			ast.IsObjectLiteralExpression(parent) ||
			ast.IsSpreadAssignment(parent) ||
			ast.IsSpreadElement(parent) ||
			(ast.IsPropertyAssignment(parent) && tsx.Unreparse(parent.Initializer()) == current) {
			current = parent
			continue
		}
		if ast.IsBinaryExpression(parent) &&
			parent.AsBinaryExpression().OperatorToken.Kind >= ast.KindFirstAssignment &&
			parent.AsBinaryExpression().OperatorToken.Kind <= ast.KindLastAssignment &&
			tsx.Unreparse(parent.AsBinaryExpression().Left) == current {
			return true
		}
		return (ast.IsForInStatement(parent) || ast.IsForOfStatement(parent)) && tsx.Unreparse(parent.Initializer()) == current
	}
	return false
}

func isMemberAccessOn(parent *ast.Node, node *ast.Node) bool {
	return parent != nil &&
		(ast.IsPropertyAccessExpression(parent) || ast.IsElementAccessExpression(parent)) &&
		tsx.Unreparse(parent.Expression()) == node
}

func isMemberRead(reference *ast.Node) bool {
	node := reference
	if !isMemberAccessOn(tsx.Parent(node), node) {
		return false
	}
	for isMemberAccessOn(tsx.Parent(node), node) {
		node = tsx.Parent(node)
		for tsx.Parent(node) != nil && ast.IsParenthesizedExpression(tsx.Parent(node)) {
			node = tsx.Parent(node)
		}
	}
	outer := tsx.Parent(node)
	if ast.IsDeleteExpression(outer) {
		return false
	}
	if ast.IsPrefixUnaryExpression(outer) {
		operator := outer.AsPrefixUnaryExpression().Operator
		return operator != ast.KindPlusPlusToken && operator != ast.KindMinusMinusToken
	}
	if ast.IsPostfixUnaryExpression(outer) {
		operator := outer.AsPostfixUnaryExpression().Operator
		return operator != ast.KindPlusPlusToken && operator != ast.KindMinusMinusToken
	}
	if ast.IsCallExpression(outer) && tsx.Unreparse(outer.Expression()) == node {
		return false
	}
	if ast.IsTaggedTemplateExpression(outer) && tsx.Unreparse(outer.AsTaggedTemplateExpression().Tag) == node {
		return false
	}
	if (ast.IsForInStatement(outer) || ast.IsForOfStatement(outer)) && tsx.Unreparse(outer.Initializer()) == node {
		return false
	}
	if ast.IsBinaryExpression(outer) &&
		outer.AsBinaryExpression().OperatorToken.Kind >= ast.KindFirstAssignment &&
		outer.AsBinaryExpression().OperatorToken.Kind <= ast.KindLastAssignment &&
		tsx.Unreparse(outer.AsBinaryExpression().Left) == node {
		return false
	}
	return !isInsideAssignmentTarget(node)
}

// propertyLookupKind is the `kind` of PropertyLookupResult.
type propertyLookupKind string

const (
	propertyLookupFound   propertyLookupKind = "found"
	propertyLookupAbsent  propertyLookupKind = "absent"
	propertyLookupUnknown propertyLookupKind = "unknown"
)

// propertyLookupResult is PropertyLookupResult: value is set for propertyLookupFound only.
type propertyLookupResult struct {
	kind  propertyLookupKind
	value *ast.Node
}

func lookupEffectiveProperty(receiver *ast.Node, key string, context *model.SecurityRuleContext, depth int, visited map[*ast.Node]bool) propertyLookupResult {
	if visited[receiver] {
		return propertyLookupResult{kind: propertyLookupUnknown}
	}
	visited[receiver] = true
	defer delete(visited, receiver)
	properties := receiver.Properties()
	for index := len(properties) - 1; index >= 0; index-- {
		property := properties[index]
		if ast.IsSpreadAssignment(property) {
			if depth >= maxPayloadDepth {
				return propertyLookupResult{kind: propertyLookupUnknown}
			}
			spread := resolveScalarObject(property.Expression(), context, depth+1)
			if spread == nil || !ast.IsObjectLiteralExpression(spread) {
				return propertyLookupResult{kind: propertyLookupUnknown}
			}
			nested := lookupEffectiveProperty(spread, key, context, depth+1, visited)
			if nested.kind != propertyLookupAbsent {
				return nested
			}
			continue
		}
		name, hasName := coresyntaxast.StaticPropertyName(property.Name(), context.Checker)
		if !hasName {
			if property.Name() != nil && ast.IsComputedPropertyName(property.Name()) {
				return propertyLookupResult{kind: propertyLookupUnknown}
			}
			continue
		}
		if name != key {
			continue
		}
		if ast.IsPropertyAssignment(property) {
			return propertyLookupResult{kind: propertyLookupFound, value: unwrap(property.Initializer())}
		}
		if ast.IsShorthandPropertyAssignment(property) {
			return propertyLookupResult{kind: propertyLookupFound, value: property.Name()}
		}
		if ast.IsGetAccessorDeclaration(property) {
			getterValue := coresyntaxast.DirectGetterValue(property)
			if getterValue == nil {
				return propertyLookupResult{kind: propertyLookupUnknown}
			}
			return propertyLookupResult{kind: propertyLookupFound, value: unwrap(getterValue)}
		}
		return propertyLookupResult{kind: propertyLookupUnknown}
	}
	return propertyLookupResult{kind: propertyLookupAbsent}
}

// resolveScalarObject returns nil when TypeScript returns undefined.
func resolveScalarObject(expression *ast.Node, context *model.SecurityRuleContext, depth int) *ast.Node {
	if depth >= maxPayloadDepth {
		return nil
	}
	resolved := maintanalysis.StableConstValue(expression, context.Checker, isMemberRead)
	if resolved == nil {
		return nil
	}
	if ast.IsPropertyAccessExpression(resolved) || ast.IsElementAccessExpression(resolved) {
		member := resolveScalarMember(resolved, context, depth+1)
		if member == nil {
			return nil
		}
		return maintanalysis.StableConstValue(member, context.Checker, isMemberRead)
	}
	return resolved
}

// resolveScalarMember's node is a PropertyAccessExpression or ElementAccessExpression; nil is undefined.
func resolveScalarMember(node *ast.Node, context *model.SecurityRuleContext, depth int) *ast.Node {
	key, hasKey := coresyntaxast.StaticMemberName(node)
	if !hasKey {
		return nil
	}
	receiver := resolveScalarObject(node.Expression(), context, depth)
	if receiver == nil || !ast.IsObjectLiteralExpression(receiver) {
		return nil
	}
	result := lookupEffectiveProperty(receiver, key, context, depth, map[*ast.Node]bool{})
	if result.kind == propertyLookupFound {
		return result.value
	}
	return nil
}

// visitScalarNode's origin is nil when TypeScript omits it.
func visitScalarNode(node *ast.Node, checkDatabase bool, seen map[*ast.Node]bool, context *model.SecurityRuleContext, origin *ast.Node) {
	if ast.IsFunctionLike(node) {
		return
	}
	if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) {
		scalarOrigin := origin
		if scalarOrigin == nil {
			scalarOrigin = node
		}
		if exposurecors.IsSuppressedPayloadNode(scalarOrigin, context) {
			return
		}
		selected := resolveScalarMember(node, context, 0)
		if selected == nil || seen[selected] {
			return
		}
		seen[selected] = true
		if !secexposure.UnderNonProductionGuard(node) {
			exposurecors.CheckStackReads(selected, context)
			if checkDatabase {
				exposurecors.CheckDatabaseBody(selected, context, false)
			}
		}
		visitScalarNode(selected, checkDatabase, seen, context, scalarOrigin)
		return
	}
	if ast.IsPropertyAssignment(node) {
		visitScalarNode(node.Initializer(), checkDatabase, seen, context, origin)
		return
	}
	if ast.IsShorthandPropertyAssignment(node) || ast.IsIdentifier(node) {
		scalarOrigin := origin
		if scalarOrigin == nil {
			scalarOrigin = node
		}
		resolved := checkResolvedScalar(node, scalarOrigin, checkDatabase, seen, context)
		if resolved != nil {
			visitScalarNode(resolved, checkDatabase, seen, context, scalarOrigin)
		}
		return
	}
	tsx.ForEachChild(node, func(child *ast.Node) {
		visitScalarNode(child, checkDatabase, seen, context, origin)
	})
}

func checkScalarInitializers(body *ast.Node, checkDatabase bool, context *model.SecurityRuleContext) {
	if secexposure.UnderNonProductionGuard(body) {
		return
	}
	visitScalarNode(body, checkDatabase, map[*ast.Node]bool{body: true}, context, nil)
}

// `c` in a Hono route handler `(c) => ...`, or in an error handler `app.onError((err, c) => ...)`.
func isHonoContext(receiver *ast.Node, context *model.SecurityRuleContext) bool {
	if !ast.IsIdentifier(receiver) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(receiver)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsParameterDeclaration(symbol.ValueDeclaration) {
		return false
	}
	declaration := symbol.ValueDeclaration
	handler := tsx.Parent(declaration)
	position := slices.Index(tsx.Parameters(handler), declaration)
	if position == 0 {
		return requestsources.IsHonoHandler(handler)
	}
	return position == 1 && exposurecors.IsHonoErrorHandler(handler, context)
}

// The module export a callee names: an imported helper, or a member of a namespace import
// (`kit.json`, `h3.createError`). Nil is undefined.
func helperBinding(callee *ast.Node, context *model.SecurityRuleContext) *model.ModuleBinding {
	if !ast.IsPropertyAccessExpression(callee) {
		return securitybindings.ImportedFrom(callee, context.Checker)
	}
	namespace := securitybindings.ImportedFrom(unwrap(callee.Expression()), context.Checker)
	if namespace != nil && namespace.Exported != nil && *namespace.Exported == "*" {
		return &model.ModuleBinding{Module: namespace.Module, Exported: ptrOf(callee.Name().Text())}
	}
	return nil
}

// A Nuxt auto-import has no declaration, or only the global ones Nuxt generates under `.nuxt/`.
func isNuxtAutoImport(callee *ast.Node, context *model.SecurityRuleContext) bool {
	if !ast.IsIdentifier(callee) || !nuxtServerFile.Test(ast.GetSourceFileOfNode(callee).FileName()) {
		return false
	}
	var declarations []*ast.Node
	if symbol := context.Checker.GetSymbolAtLocation(callee); symbol != nil {
		declarations = symbol.Declarations
	}
	return !slices.ContainsFunc(declarations, func(declaration *ast.Node) bool {
		return !nuxtGeneratedFile.Test(system.NormalizeSlashes(ast.GetSourceFileOfNode(declaration).FileName()))
	})
}

// The h3 helper a callee names: imported from h3/Nitro, or auto-imported in a Nuxt `server/` file. ok is false for
// undefined.
func h3HelperName(callee *ast.Node, context *model.SecurityRuleContext) (name string, ok bool) {
	binding := helperBinding(callee, context)
	if binding != nil {
		if slices.Contains(h3Modules, binding.Module) && binding.Exported != nil {
			return *binding.Exported, true
		}
		return "", false
	}
	if isNuxtAutoImport(callee, context) {
		return callee.Text(), true
	}
	return "", false
}

// Follow the bounded local aliases of an object or array passed to a response helper.
func localConst(value *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	node := unwrap(value)
	for depth := 0; depth < maxPayloadDepth && ast.IsIdentifier(node); depth++ {
		initializer := sharedmisc.ConstInitializer(node, context.Checker)
		if initializer == nil {
			break
		}
		node = initializer
	}
	return node
}

func localPayload(value *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	node := localConst(value, context)
	if ast.IsObjectLiteralExpression(node) || ast.IsArrayLiteralExpression(node) {
		return node
	}
	return unwrap(value)
}

func createErrorHelpers() exposurecors.CreateErrorHelpers {
	return exposurecors.CreateErrorHelpers{
		LocalConst:              localConst,
		LocalPayload:            localPayload,
		CheckScalarInitializers: checkScalarInitializers,
	}
}

func checkImportedHelper(call *ast.Node, context *model.SecurityRuleContext) {
	callee := unwrap(call.Expression())
	binding := helperBinding(callee, context)
	first := astkit.Argument(call, 0)
	second := astkit.Argument(call, 1)
	exported := ""
	if binding != nil && binding.Exported != nil {
		exported = *binding.Exported
	}
	if binding != nil && binding.Module == svelteKitModule {
		if binding.Exported != nil && exported == "json" {
			checkResponse(first, second, context)
		} else if binding.Exported != nil && exported == "error" {
			checkResponse(second, first, context)
		}
		return
	}
	if binding != nil && remixModule.Test(binding.Module) && slices.Contains(remixResponders, exported) {
		checkResponse(first, second, context)
		return
	}
	if name, ok := h3HelperName(callee, context); ok && name == "createError" {
		exposurecors.CheckCreateError(call, first, context, createErrorHelpers())
	}
}

// FrameworkErrorResponsesCheckCall is checkCall of framework-error-responses.ts.
func FrameworkErrorResponsesCheckCall(call *ast.Node, context *model.SecurityRuleContext) {
	callee := unwrap(call.Expression())
	if ast.IsPropertyAccessExpression(callee) &&
		slices.Contains(honoWriters, callee.Name().Text()) &&
		isHonoContext(unwrap(callee.Expression()), context) {
		checkResponse(astkit.Argument(call, 0), astkit.Argument(call, 1), context)
		return
	}
	checkImportedHelper(call, context)
}

func isH3Handler(handler *ast.Node, context *model.SecurityRuleContext) bool {
	registration := tsx.Parent(handler)
	if registration == nil || !ast.IsCallExpression(registration) {
		return false
	}
	arguments := tsx.Arguments(registration)
	if len(arguments) == 0 || tsx.Unreparse(arguments[0]) != handler {
		return false
	}
	name, ok := h3HelperName(unwrap(registration.Expression()), context)
	return ok && slices.Contains(h3HandlerFactories, name)
}

// A value returned from a server action or an h3 handler is the response body. Returned calls are
// left to the call checks, and h3 turns a returned Error into its own masked error response.
func checkReturnedValue(value *ast.Node, handler *ast.Node, context *model.SecurityRuleContext) {
	returned := secexposure.UnwrapAwaited(value)
	if returned == nil || ast.IsCallExpression(returned) || ast.IsNewExpression(returned) {
		return
	}
	if secexposure.UnderNonProductionGuard(returned) {
		return
	}
	resolved := localConst(returned, context)
	body := returned
	if ast.IsObjectLiteralExpression(resolved) || ast.IsArrayLiteralExpression(resolved) {
		body = resolved
	}
	if !requestsources.IsServerAction(handler) &&
		(!isH3Handler(handler, context) ||
			ast.IsIdentifier(resolved) ||
			ast.IsCallExpression(resolved) ||
			ast.IsNewExpression(resolved)) {
		return
	}
	checkResponse(body, nil, exposurecors.LocalResponseContext(body, returned, context))
}

// FrameworkErrorResponsesCheckReturn is checkReturn of framework-error-responses.ts. The node is a ReturnStatement.
func FrameworkErrorResponsesCheckReturn(node *ast.Node, context *model.SecurityRuleContext) {
	handler := tsx.FindAncestor(tsx.Parent(node), ast.IsFunctionLike)
	if handler != nil {
		checkReturnedValue(tsx.Unreparse(node.Expression()), handler, context)
	}
}

// CheckArrowBody is checkArrowBody of framework-error-responses.ts. The node is an ArrowFunction.
func CheckArrowBody(node *ast.Node, context *model.SecurityRuleContext) {
	body := tsx.Unreparse(node.Body())
	if !ast.IsBlock(body) {
		checkReturnedValue(body, node, context)
	}
}
