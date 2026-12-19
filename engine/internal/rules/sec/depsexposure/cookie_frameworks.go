// Port of lib/security/exposure/cookie-frameworks.ts.
// cookie-missing-security-flags: the cookie writers of Next.js, SvelteKit, Hono, h3/Nuxt and
// Remix/React Router. Each framework's own defaults decide which flags count as missing, and each
// writer needs import, type or file-route evidence, because `.cookies.set` and `setCookie` are
// shared names.
package depsexposure

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// CookieDefaults is the defaults of one framework's cookie writer. Optional booleans of the TS are plain bools: the
// TS readers treat a missing flag as false.
type CookieDefaults struct {
	HttpOnlyDefault bool
	SecureDefault   bool
	// SecureForced is set whatever the options say, as Hono does for prefixed cookies.
	SecureForced bool
	// UndefinedKeepsDefault: an explicit `undefined` option restores the default instead of dropping the attribute.
	UndefinedKeepsDefault bool
	SameSiteDefault       bool
}

// CookieWrite is one cookie a framework call writes: its name, value and options expressions, and that framework's
// defaults. Name, Value and Options are nil where the TS has undefined.
type CookieWrite struct {
	Node     *ast.Node
	Name     *ast.Node
	Value    *ast.Node
	Options  *ast.Node
	Defaults CookieDefaults
	// AlwaysSensitive: a session storage cookie carries the session whatever it is called.
	AlwaysSensitive bool
}

var koaDefaults = CookieDefaults{HttpOnlyDefault: true}
var noDefaults = CookieDefaults{HttpOnlyDefault: false}

// SvelteKit `cookies.set` defaults to httpOnly, secure (outside localhost) and sameSite=lax.
var svelteKitDefaults = CookieDefaults{HttpOnlyDefault: true, SecureDefault: true, SameSiteDefault: true}

// Remix and React Router `createCookie` default to sameSite=lax only.
var remixDefaults = CookieDefaults{HttpOnlyDefault: false, SameSiteDefault: true}

var svelteKitServerFile = jsre.MustCompile(`(?:^|[\\/])(?:\+server|\+page\.server|\+layout\.server|hooks\.server)\.[cm]?[jt]s$`, "")
var nuxtServerFile = jsre.MustCompile(`(?:^|[\\/])server[\\/](?:api|routes|middleware)[\\/]`, "")
var h3Modules = map[string]bool{"h3": true, "nitropack": true, "nitropack/runtime": true, "#imports": true}
var remixModules = map[string]bool{
	"@remix-run/node":           true,
	"@remix-run/cloudflare":     true,
	"@remix-run/deno":           true,
	"@remix-run/server-runtime": true,
	"@vercel/remix":             true,
	"react-router":              true,
	"@react-router/node":        true,
	"@react-router/cloudflare":  true,
}
var remixSessionStorages = map[string]bool{
	"createCookieSessionStorage":    true,
	"createSessionStorage":          true,
	"createMemorySessionStorage":    true,
	"createFileSessionStorage":      true,
	"createWorkersKVSessionStorage": true,
}

// Hono forces secure on `__Secure-` and `__Host-` cookies.
var honoSecurePrefixes = map[string]bool{"secure": true, "host": true}

const cookieFrameworksMaxAliasDepth = 3 // maxAliasDepth of cookie-frameworks.ts

func isSvelteKitServerFile(sourceFile *ast.SourceFile) bool {
	return svelteKitServerFile.Test(sourceFile.FileName())
}

// argumentAt is `call.arguments[index]`: nil where the TS has undefined.
func argumentAt(arguments []*ast.Node, index int) *ast.Node {
	if index < len(arguments) {
		return arguments[index]
	}
	return nil
}

// The identifier a call or member chain starts from: `NextResponse` in `NextResponse.next().cookies`.
func chainRootIdentifier(expression *ast.Node) *ast.Node {
	node := secexposure.UnwrapAwaited(expression)
	for node != nil && (ast.IsPropertyAccessExpression(node) || ast.IsCallExpression(node) || ast.IsNewExpression(node)) {
		node = secexposure.UnwrapAwaited(node.Expression())
	}
	if node != nil && ast.IsIdentifier(node) {
		return node
	}
	return nil
}

// Only a `const` is followed: a reassigned binding may hold something else at the call.
func constantInitializer(identifier *ast.Node, context *rule.Context) *ast.Node {
	var declaration *ast.Node
	if symbol := context.Checker.GetSymbolAtLocation(identifier); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	return sharedmisc.UnwrapExpression(declaration.Initializer())
}

// 'NextResponse' or 'NextRequest' when the value comes from `next/server`: `NextResponse.next()`, a
// variable it initialises, or a parameter annotated with the type. ok is false where the TS returns undefined.
func nextServerExport(expression *ast.Node, context *rule.Context, depth int) (exported string, ok bool) {
	root := chainRootIdentifier(expression)
	if root == nil || depth > cookieFrameworksMaxAliasDepth {
		return "", false
	}
	binding := securitybindings.ImportedFrom(root, context.Checker)
	if binding == nil {
		binding = securitybindings.DeclaredTypeImport(root, context.Checker)
	}
	if binding != nil {
		if binding.Module == "next/server" && binding.Exported != nil {
			return *binding.Exported, true
		}
		return "", false
	}
	initializer := constantInitializer(root, context)
	if initializer == nil {
		return "", false
	}
	return nextServerExport(initializer, context, depth+1)
}

// `cookies()` from `next/headers`, awaited or not, or a variable holding it.
func isNextCookieStore(expression *ast.Node, context *rule.Context, depth int) bool {
	node := secexposure.UnwrapAwaited(expression)
	if node == nil || depth > cookieFrameworksMaxAliasDepth {
		return false
	}
	if ast.IsIdentifier(node) {
		initializer := constantInitializer(node, context)
		return initializer != nil && isNextCookieStore(initializer, context, depth+1)
	}
	if !ast.IsCallExpression(node) {
		return false
	}
	binding := securitybindings.ImportedFrom(sharedmisc.UnwrapExpression(node.Expression()), context.Checker)
	return binding != nil && binding.Module == "next/headers" && binding.Exported != nil && *binding.Exported == "cookies"
}

func isSvelteKitImport(expression *ast.Node, exported string, context *rule.Context) bool {
	binding := securitybindings.DeclaredTypeImport(expression, context.Checker)
	return binding != nil && binding.Module == "@sveltejs/kit" && binding.Exported != nil && *binding.Exported == exported
}

// `cookies` destructured from the event parameter of a SvelteKit server route, or annotated with
// the kit's `Cookies` type.
func isSvelteKitCookies(expression *ast.Node, context *rule.Context) bool {
	if !ast.IsIdentifier(expression) {
		return false
	}
	if isSvelteKitImport(expression, "Cookies", context) {
		return true
	}
	if !isSvelteKitServerFile(context.File) {
		return false
	}
	var declaration *ast.Node
	if symbol := context.Checker.GetSymbolAtLocation(expression); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	return declaration != nil &&
		ast.IsBindingElement(declaration) &&
		ast.IsObjectBindingPattern(declaration.Parent) &&
		ast.IsParameterDeclaration(declaration.Parent.Parent)
}

// The defaults of the cookie store a `.set(...)` call writes to, or undefined when it is not a
// known cookie store. `ctx.cookies.set` keeps Koa's defaults unless the owner is proven to be Next
// or SvelteKit.
func cookieStoreDefaults(receiver *ast.Node, context *rule.Context) *CookieDefaults {
	node := secexposure.UnwrapAwaited(receiver)
	if ast.IsPropertyAccessExpression(node) && node.Name().Text() == "cookies" {
		owner, _ := nextServerExport(node.Expression(), context, 0)
		if owner == "NextResponse" {
			defaults := noDefaults
			return &defaults
		}
		// Request cookies are forwarded to the route, never sent to the browser.
		if owner == "NextRequest" {
			return nil
		}
		defaults := koaDefaults
		if isSvelteKitServerFile(context.File) || isSvelteKitImport(node.Expression(), "RequestEvent", context) {
			defaults = svelteKitDefaults
		}
		return &defaults
	}
	if isNextCookieStore(node, context, 0) {
		defaults := noDefaults
		return &defaults
	}
	if isSvelteKitCookies(node, context) {
		defaults := svelteKitDefaults
		return &defaults
	}
	return nil
}

// CookieStoreDefaults is cookieStoreDefaults of cookie-frameworks.ts (nil is undefined).
func CookieStoreDefaults(receiver *ast.Node, context *rule.Context) *CookieDefaults {
	return cookieStoreDefaults(receiver, context)
}

// Next's `cookies.set({ name, value, httpOnly, ... })` states the cookie in one object.
func objectFormWrite(call *ast.Node, context *rule.Context) *CookieWrite {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	arguments := tsx.Arguments(call)
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "set" || len(arguments) != 1 {
		return nil
	}
	options := secexposure.ObjectLiteralOf(arguments[0], context.Checker)
	if options == nil {
		return nil
	}
	nameProperty := secexposure.LiteralsFindProperty(options, "name")
	if nameProperty == nil || nameProperty.Value == nil {
		return nil
	}
	defaults := cookieStoreDefaults(callee.Expression(), context)
	if defaults == nil {
		return nil
	}
	var value *ast.Node
	if valueProperty := secexposure.LiteralsFindProperty(options, "value"); valueProperty != nil {
		value = valueProperty.Value
	}
	return &CookieWrite{Node: callee.Name(), Name: nameProperty.Value, Value: value, Options: options, Defaults: *defaults}
}

// Nuxt auto-imports h3's helpers into server routes, so an unimported call there is h3's unless the
// file declares the name itself.
func isNuxtAutoImport(callee *ast.Node, context *rule.Context) bool {
	if !nuxtServerFile.Test(context.File.FileName()) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(callee)
	if symbol == nil {
		return true
	}
	for _, declaration := range symbol.Declarations {
		if !ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
			return false
		}
	}
	return true
}

// Hono `setCookie(c, name, value, opts)` and `setSignedCookie(c, name, value, secret, opts)`; h3
// `setCookie(event, name, value, opts)`. Neither sets a security flag by default; Hono's `prefix`
// option forces secure. module is "" where the TS has undefined.
func setCookieWrite(call *ast.Node, callee *ast.Node, exported string, module string, context *rule.Context) *CookieWrite {
	hono := module == "hono/cookie"
	var h3 bool
	if module != "" {
		h3 = h3Modules[module]
	} else {
		h3 = isNuxtAutoImport(callee, context)
	}
	signed := exported == "setSignedCookie"
	if !hono && !(h3 && !signed) {
		return nil
	}
	arguments := tsx.Arguments(call)
	name := argumentAt(arguments, 1)
	value := argumentAt(arguments, 2)
	optionsIndex := 3
	if signed {
		optionsIndex = 4
	}
	options := argumentAt(arguments, optionsIndex)
	var literal *ast.Node
	if options != nil {
		literal = secexposure.ObjectLiteralOf(options, context.Checker)
	}
	var prefix *ast.Node
	if hono && literal != nil {
		if prefixProperty := secexposure.LiteralsFindProperty(literal, "prefix"); prefixProperty != nil {
			prefix = sharedmisc.UnwrapExpression(prefixProperty.Value)
		}
	}
	// `prefix: COOKIE_PREFIX` with `const COOKIE_PREFIX = 'host'` forces secure too.
	prefixValue := prefix
	if prefix != nil && ast.IsIdentifier(prefix) {
		prefixValue = constantInitializer(prefix, context)
	}
	prefixed := prefixValue != nil && ast.IsStringLiteralLike(prefixValue) && honoSecurePrefixes[prefixValue.Text()]
	defaults := noDefaults
	if prefixed {
		defaults.SecureForced = true
	}
	return &CookieWrite{Node: callee, Name: name, Value: value, Options: options, Defaults: defaults}
}

// Remix/React Router `createCookie(name, opts)` and the session storages' `{ cookie: opts }`.
func remixWrite(call *ast.Node, callee *ast.Node, exported string, context *rule.Context) *CookieWrite {
	arguments := tsx.Arguments(call)
	if exported == "createCookie" {
		name := argumentAt(arguments, 0)
		if name == nil {
			return nil
		}
		return &CookieWrite{Node: callee, Name: name, Value: nil, Options: argumentAt(arguments, 1), Defaults: remixDefaults}
	}
	first := argumentAt(arguments, 0)
	storageOptions := secexposure.ObjectLiteralOf(first, context.Checker)
	// Storage options that cannot be read statically may carry any cookie flags.
	if first != nil && (storageOptions == nil || !secexposure.IsFullyLiteral(storageOptions)) {
		return nil
	}
	var cookie *secexposure.FoundProperty
	if storageOptions != nil {
		cookie = secexposure.LiteralsFindProperty(storageOptions, "cookie")
	}
	var options *ast.Node
	if cookie != nil {
		options = secexposure.ObjectLiteralOf(cookie.Value, context.Checker)
	}
	// A storage given a `createCookie` result is checked at that call.
	if cookie != nil && options == nil {
		return nil
	}
	node := callee
	if cookie != nil {
		node = cookie.Property
	}
	var name *ast.Node
	if options != nil {
		if nameProperty := secexposure.LiteralsFindProperty(options, "name"); nameProperty != nil {
			name = nameProperty.Value
		}
	}
	return &CookieWrite{Node: node, Name: name, Value: nil, Options: options, Defaults: remixDefaults, AlwaysSensitive: true}
}

// FrameworkCookieWrite is frameworkCookieWrite of cookie-frameworks.ts (nil is undefined).
func FrameworkCookieWrite(call *ast.Node, context *rule.Context) *CookieWrite {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if ast.IsPropertyAccessExpression(callee) && ast.IsIdentifier(callee.Name()) &&
		(callee.Name().Text() == "setCookie" || callee.Name().Text() == "setSignedCookie") {
		namespace := securitybindings.ImportedFrom(sharedmisc.UnwrapExpression(callee.Expression()), context.Checker)
		if namespace != nil && namespace.Exported != nil && *namespace.Exported == "*" {
			return setCookieWrite(call, callee.Name(), callee.Name().Text(), namespace.Module, context)
		}
	}
	if !ast.IsIdentifier(callee) {
		return objectFormWrite(call, context)
	}
	binding := securitybindings.ImportedFrom(callee, context.Checker)
	exported := callee.Text()
	if binding != nil && binding.Exported != nil {
		exported = *binding.Exported
	}
	if exported == "setCookie" || exported == "setSignedCookie" {
		module := ""
		if binding != nil {
			module = binding.Module
		}
		return setCookieWrite(call, callee, exported, module, context)
	}
	if binding == nil || !remixModules[binding.Module] {
		return nil
	}
	if exported == "createCookie" || remixSessionStorages[exported] {
		return remixWrite(call, callee, exported, context)
	}
	return nil
}
