// Port of lib/security/exposure/trust-boundary.ts.
// `trust-boundary-violation`: request data written into application-wide state that every request and every rendered
// view trusts: Express `app.locals` (also through `req.app` / `res.app`) and Koa `app.context`. Per-user stores such
// as the session are left alone: storing the caller's own input there is routine.
package exposureprototype

import (
	"slices"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// TrustBoundaryNamespace is the `import * as` namespace of trust-boundary.ts (its `checks` export). The brief names it
// Namespace for every file of this package, so it is prefixed with the file stem. Registered in register.go.
var TrustBoundaryNamespace model.SecurityCheckModule

const trustBoundaryRuleId = "trust-boundary-violation"

var sharedStores = map[string]bool{"locals": true, "context": true}
var appModules = map[string]bool{"express": true, "koa": true}

// `@types/express` and `@types/koa` normalize to these names.
var appTypeModules = map[string]bool{"express": true, "express-serve-static-core": true, "koa": true}

// Express names its app `Application` (and `Express`, what `express()` returns); Koa's class is `Application`.
var appTypeNames = map[string]bool{"Application": true, "Express": true}

func trustBoundaryDeclarationOf(identifier *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	symbol := context.Checker.GetSymbolAtLocation(identifier)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	return symbol.Declarations[0]
}

// `express()`, `new Koa()` or `new (require('koa'))()`.
func isAppFactory(initializer *ast.Node, context *model.SecurityRuleContext) bool {
	if initializer == nil {
		return false
	}
	created := unwrap(initializer)
	if !ast.IsCallExpression(created) && !ast.IsNewExpression(created) {
		return false
	}
	imported := securitybindings.ImportedFrom(unwrap(created.Expression()), context.Checker)
	return imported != nil && appModules[imported.Module]
}

// The annotated type is the application type that Express or Koa declares. When the checker cannot resolve it
// (package not installed), the annotation's name must be imported from one of them; a local or unrelated type named
// `Application` is not an app, and neither is Express's per-request `Response`.
func hasAppType(app *ast.Node, context *model.SecurityRuleContext) bool {
	appType := context.Checker.GetTypeAtLocation(app)
	typeSymbol := appType.Symbol()
	if typeSymbol == nil && appType.Alias() != nil {
		typeSymbol = appType.Alias().Symbol()
	}
	if typeSymbol != nil && len(typeSymbol.Declarations) > 0 {
		declaringModule := securitybindings.DeclaringModule(typeSymbol.Declarations[0], context.Context)
		return appTypeNames[typeSymbol.Name] && declaringModule != nil && appTypeModules[*declaringModule]
	}
	imported := securitybindings.DeclaredTypeImport(app, context.Checker)
	if imported == nil || !appTypeModules[imported.Module] {
		return false
	}
	exported := ""
	if imported.Exported != nil {
		exported = *imported.Exported
	}
	// Koa's default export is its `Application` class.
	return appTypeNames[exported] || (imported.Module == "koa" && exported == "default")
}

// An `app` binding created by Express or Koa, or declared with an Express or Koa application type. A fresh `{ locals:
// {} }` object named `app` lives only as long as the request.
func isAppBinding(app *ast.Node, context *model.SecurityRuleContext) bool {
	declaration := trustBoundaryDeclarationOf(app, context)
	if declaration == nil || (!ast.IsVariableDeclaration(declaration) && !ast.IsParameterDeclaration(declaration)) {
		return false
	}
	if declaration.Type() != nil {
		return hasAppType(app, context)
	}
	return ast.IsVariableDeclaration(declaration) && isAppFactory(declaration.Initializer(), context)
}

// `req.app`, `res.app` or `ctx.app` on a handler parameter; `req.body.app` is request data.
func isRequestApp(owner *ast.Node, context *model.SecurityRuleContext) bool {
	holder := unwrap(owner.Expression())
	if owner.Name().Text() != "app" || !ast.IsIdentifier(holder) {
		return false
	}
	declaration := trustBoundaryDeclarationOf(holder, context)
	return declaration != nil && ast.IsParameterDeclaration(declaration)
}

// `req.app.locals`, `app.locals`, `ctx.app.context`: the store a write lands in.
func isSharedStore(node *ast.Node, context *model.SecurityRuleContext) bool {
	store := unwrap(node)
	if !ast.IsPropertyAccessExpression(store) || !sharedStores[store.Name().Text()] {
		return false
	}
	owner := unwrap(store.Expression())
	if ast.IsIdentifier(owner) {
		return owner.Text() == "app" && isAppBinding(owner, context)
	}
	return ast.IsPropertyAccessExpression(owner) && isRequestApp(owner, context)
}

func trustBoundaryReport(node *ast.Node, value *ast.Node, context *model.SecurityRuleContext) {
	// Any anchored allowlist validates a stored value, including a single character class with spaces and dots as
	// schema validators write them; escaping for another sink's syntax does not.
	trace := context.Taint.Trace(value, model.SinkKindTrustBoundary, nil)
	if trace == nil {
		return
	}
	context.Report(
		node,
		trustBoundaryRuleId,
		"Request data (`"+trace.Label+"`) is stored in application-wide state that every later request and view trusts. Validate it against an allowlist first, or keep it in per-request or per-user state.",
		"",
		rule.NewObject().Set("taint", trace),
	)
}

// `req.app.locals.banner = req.query.text` and `req.app.locals['banner'] = ...`.
func trustBoundaryCheckAssignment(expression *ast.Node, context *model.SecurityRuleContext) {
	binary := expression.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindEqualsToken {
		return
	}
	target := unwrap(binary.Left)
	if !ast.IsPropertyAccessExpression(target) && !ast.IsElementAccessExpression(target) {
		return
	}
	if !isSharedStore(target.Expression(), context) {
		return
	}
	trustBoundaryReport(target, binary.Right, context)
}

// copiedValue is one value copied into the store. keys lists the property names it may write; hasKeys is false when
// they are unknown (a variable source, a spread of one, or a computed key), so it may replace any earlier key.
type copiedValue struct {
	node    *ast.Node
	value   *ast.Node
	keys    []string
	hasKeys bool
}

// staticKey returns ok false where the TS returns undefined.
func staticKey(name *ast.Node) (key string, ok bool) {
	if ast.IsIdentifier(name) || ast.IsStringLiteralLike(name) || ast.IsNumericLiteral(name) {
		return name.Text(), true
	}
	return "", false
}

// The keys an expression writes when spread or assigned, if it is an object literal of static keys.
func literalKeys(expression *ast.Node) (keys []string, ok bool) {
	value := unwrap(expression)
	if !ast.IsObjectLiteralExpression(value) {
		return nil, false
	}
	keys = []string{}
	for _, property := range value.Properties() {
		if ast.IsSpreadAssignment(property) || property.Name() == nil {
			return nil, false
		}
		key, known := staticKey(property.Name())
		if !known {
			return nil, false
		}
		keys = append(keys, key)
	}
	return keys, true
}

func copiedValues(source *ast.Node) []copiedValue {
	value := unwrap(source)
	if !ast.IsObjectLiteralExpression(value) {
		keys, hasKeys := literalKeys(source)
		return []copiedValue{{node: source, value: source, keys: keys, hasKeys: hasKeys}}
	}
	var result []copiedValue
	for _, property := range value.Properties() {
		if ast.IsSpreadAssignment(property) {
			keys, hasKeys := literalKeys(property.Expression())
			result = append(result, copiedValue{node: property, value: property.Expression(), keys: keys, hasKeys: hasKeys})
			continue
		}
		var keys []string
		hasKeys := false
		if property.Name() != nil {
			if key, known := staticKey(property.Name()); known {
				keys, hasKeys = []string{key}, true
			}
		}
		if ast.IsPropertyAssignment(property) {
			result = append(result, copiedValue{node: property, value: property.Initializer(), keys: keys, hasKeys: hasKeys})
		} else if ast.IsShorthandPropertyAssignment(property) {
			result = append(result, copiedValue{node: property, value: property.Name(), keys: keys, hasKeys: hasKeys})
		}
	}
	return result
}

// A later value that writes every key this one writes, or may write any key, discards it.
func isReplaced(copied copiedValue, later []copiedValue) bool {
	if !copied.hasKeys {
		return false
	}
	for _, key := range copied.keys {
		replaced := slices.ContainsFunc(later, func(next copiedValue) bool {
			return !next.hasKeys || slices.Contains(next.keys, key)
		})
		if !replaced {
			return false
		}
	}
	return true
}

// `Object.assign(req.app.locals, { banner: req.query.text })`.
func trustBoundaryCheckCall(call *ast.Node, context *model.SecurityRuleContext) {
	callee := unwrap(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "assign" {
		return
	}
	if nodeText(callee.Expression()) != "Object" {
		return
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 || !isSharedStore(arguments[0], context) {
		return
	}
	var copied []copiedValue
	for _, source := range arguments[1:] {
		copied = append(copied, copiedValues(source)...)
	}
	for index, entry := range copied {
		if !isReplaced(entry, copied[index+1:]) {
			trustBoundaryReport(entry.node, entry.value, context)
		}
	}
}
