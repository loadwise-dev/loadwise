// Port of lib/security/exposure/cors-frameworks.ts.
// cors-credentials-any-origin for Hono, h3 and AdonisJS options, and for headers given to `new
// Response`.
package secexposureunit

import (
	"slices"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/exposurecors"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// corsEntryPoint is the options argument of each recognized call and the origin forms that reflect every origin
// there. A literal '*' is left out for Hono and h3: both send `*` itself, which browsers refuse to
// combine with credentials.
type corsEntryPoint struct {
	optionsIndex    int
	allowsAnyOrigin func(origin *ast.Node) bool
	// AdonisJS defaults `credentials` to true, so only an explicit false turns it off.
	credentialsByDefault bool
	checksOriginRegex    bool
}

// `request.headers.get('origin')`, `req.headers.origin`, `c.req.header('origin')`, ending the
// expression.
var originHeaderRead = jsre.MustCompile(`(?:headers(?:\.origin|\[\s*['"]origin['"]\s*\])|\.(?:get|header)\(\s*['"]origin['"]\s*\))$`, "i")

// Bounds the `const origin = ...` chain followed from a header value.
const maxConstDepth = 4

var h3CorsFunctions = []string{"handleCors", "appendCorsHeaders", "appendCorsPreflightHeaders"}

// The single expression a function body returns: `(o) => o` or `(o) => { return o; }`. Nil is undefined.
func returnedExpression(origin *ast.Node) *ast.Node {
	if !ast.IsArrowFunction(origin) && !ast.IsFunctionExpression(origin) {
		return nil
	}
	body := tsx.Unreparse(origin.Body())
	if !ast.IsBlock(body) {
		return unwrap(body)
	}
	statements := tsx.Statements(body)
	if len(statements) == 1 && ast.IsReturnStatement(statements[0]) {
		return unwrap(statements[0].Expression())
	}
	return nil
}

// `(origin) => origin`: the request's origin goes back as the allowed one.
func returnsItsOrigin(origin *ast.Node) bool {
	if !ast.IsArrowFunction(origin) && !ast.IsFunctionExpression(origin) {
		return false
	}
	parameters := tsx.Parameters(origin)
	returned := returnedExpression(origin)
	return returned != nil &&
		len(parameters) > 0 &&
		ast.IsIdentifier(parameters[0].Name()) &&
		ast.IsIdentifier(returned) &&
		returned.Text() == parameters[0].Name().Text()
}

func isWildcard(node *ast.Node) bool {
	return node != nil && ast.IsStringLiteralLike(node) && node.Text() == "*"
}

// AdonisJS answers `true` and `'*'` with credentials by echoing the request origin.
func adonisAllowsAnyOrigin(origin *ast.Node) bool {
	if secexposure.IsTrue(origin) || isWildcard(origin) || returnsItsOrigin(origin) {
		return true
	}
	returned := returnedExpression(origin)
	return secexposure.IsTrue(returned) || isWildcard(returned)
}

var honoEntryPoint = &corsEntryPoint{
	optionsIndex:         0,
	allowsAnyOrigin:      returnsItsOrigin,
	credentialsByDefault: false,
	checksOriginRegex:    false,
}

var h3EntryPoint = &corsEntryPoint{
	optionsIndex:         1,
	allowsAnyOrigin:      func(origin *ast.Node) bool { return secexposure.IsTrue(returnedExpression(origin)) },
	credentialsByDefault: false,
	checksOriginRegex:    true,
}

var adonisEntryPoint = &corsEntryPoint{
	optionsIndex:         0,
	allowsAnyOrigin:      adonisAllowsAnyOrigin,
	credentialsByDefault: true,
	checksOriginRegex:    false,
}

// entryPointOf returns nil when TypeScript returns undefined.
func entryPointOf(call *ast.Node, context *model.SecurityRuleContext) *corsEntryPoint {
	callee := unwrap(call.Expression())
	if !ast.IsIdentifier(callee) {
		return nil
	}
	binding := securitybindings.ImportedFrom(callee, context.Checker)
	if binding == nil {
		return nil
	}
	exported := ""
	if binding.Exported != nil {
		exported = *binding.Exported
	}
	if binding.Module == "hono/cors" && binding.Exported != nil && exported == "cors" {
		return honoEntryPoint
	}
	if binding.Module == "h3" && slices.Contains(h3CorsFunctions, exported) {
		return h3EntryPoint
	}
	if binding.Module == "@adonisjs/cors" && binding.Exported != nil && exported == "defineConfig" {
		return adonisEntryPoint
	}
	return nil
}

// A spread can override any option or header written before it, so those literals prove nothing.
func hasSpread(literal *ast.Node) bool {
	return slices.ContainsFunc(literal.Properties(), ast.IsSpreadAssignment)
}

func allowsCredentials(options *ast.Node, byDefault bool) bool {
	credentials := secexposure.LiteralsFindProperty(options, "credentials")
	if credentials != nil {
		return secexposure.IsTrue(credentials.Value)
	}
	return byDefault
}

// argumentOf is call.arguments[index], nil when undefined.
func argumentOf(call *ast.Node, index int) *ast.Node {
	arguments := tsx.Arguments(call)
	if index >= len(arguments) {
		return nil
	}
	return tsx.Unreparse(arguments[index])
}

// `cors({ origin: (origin) => origin, credentials: true })` from hono/cors, `handleCors(event, {
// origin: () => true, credentials: true })` from h3 and `defineConfig({ origin: true })` from
// @adonisjs/cors.
func checkFrameworkCorsCall(call *ast.Node, context *model.SecurityRuleContext) {
	entryPoint := entryPointOf(call, context)
	if entryPoint == nil {
		return
	}
	optionsExpression := argumentOf(call, entryPoint.optionsIndex)
	options := secexposure.ObjectLiteralOf(optionsExpression, context.Checker)
	if options == nil {
		return
	}
	if entryPoint.checksOriginRegex {
		exposurecors.CheckOriginOption(options, context)
	}
	if hasSpread(options) {
		return
	}
	origin := secexposure.LiteralsFindProperty(options, "origin")
	if origin == nil {
		return
	}
	if enabled := secexposure.LiteralsFindProperty(options, "enabled"); enabled != nil && secexposure.IsFalse(enabled.Value) {
		return
	}
	if !allowsCredentials(options, entryPoint.credentialsByDefault) || !entryPoint.allowsAnyOrigin(origin.Value) {
		return
	}
	if exposurecors.UnderDevelopmentGuard(optionsExpression, context) || exposurecors.UnderDevelopmentGuard(origin.Property, context) {
		return
	}
	context.Report(origin.Property, exposurecors.RuleId, exposurecors.Message, "", nil)
}

// headerNamed returns nil when TypeScript returns undefined.
func headerNamed(headers *ast.Node, name string) *ast.Node {
	for _, property := range headers.Properties() {
		if !ast.IsPropertyAssignment(property) {
			continue
		}
		if text, ok := secexposure.NameText(property.Name()); ok && jskit.ToLowerCase(text) == name {
			return property
		}
	}
	return nil
}

// The value is the request's Origin header itself, read directly or through a local `const`, with
// at most a `?? ”` or `|| ”` fallback. A condition that only compares the header is not an echo.
func isOriginEcho(value *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	node := unwrap(value)
	if node == nil {
		return false
	}
	if ast.IsIdentifier(node) {
		var initializer *ast.Node
		if depth < maxConstDepth {
			initializer = sharedmisc.ConstInitializer(node, context.Checker)
		}
		return isOriginEcho(initializer, context, depth+1)
	}
	if ast.IsBinaryExpression(node) {
		binary := node.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		isFallback := operator == ast.KindQuestionQuestionToken || operator == ast.KindBarBarToken
		return isFallback && ast.IsStringLiteralLike(unwrap(binary.Right)) && isOriginEcho(binary.Left, context, depth)
	}
	isRead := ast.IsCallExpression(node) || ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node)
	return isRead && originHeaderRead.Test(context.NodeText(node))
}

// The object literal behind `headers: {...}`, `headers: name` or the shorthand `{ headers }`, whose
// name resolves to the property rather than the variable.
func headersLiteral(options *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	headers := secexposure.LiteralsFindProperty(options, "headers")
	if headers == nil || !ast.IsShorthandPropertyAssignment(headers.Property) {
		var value *ast.Node
		if headers != nil {
			value = headers.Value
		}
		return secexposure.ObjectLiteralOf(value, context.Checker)
	}
	symbol := context.Checker.GetShorthandAssignmentValueSymbol(headers.Property)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if !ast.IsVariableDeclaration(declaration) || !coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return nil
	}
	initializer := unwrap(declaration.Initializer())
	if initializer != nil && ast.IsObjectLiteralExpression(initializer) {
		return initializer
	}
	return nil
}

// Names of the local consts in the enclosing function that hold the request origin, so an
// allowlist check on `origin` also covers a header that reads the header again.
func originAliases(use *ast.Node, context *model.SecurityRuleContext) []string {
	scope := tsx.FindAncestor(use, ast.IsFunctionLike)
	var names []string
	if scope == nil {
		return names
	}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsVariableDeclaration(node) && ast.IsIdentifier(node.Name()) && isOriginEcho(node.Initializer(), context, 0) {
			names = append(names, node.Name().Text())
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return names
}

// `{ headers: { 'Access-Control-Allow-Origin': request.headers.get('origin'),
// 'Access-Control-Allow-Credentials': 'true' } }`. Guards count both at the header and at the
// response that sends it, since the headers may be built before an allowlist check.
func checkResponseInit(init *ast.Node, use *ast.Node, context *model.SecurityRuleContext) {
	options := secexposure.ObjectLiteralOf(init, context.Checker)
	var headers *ast.Node
	if options != nil {
		headers = headersLiteral(options, context)
	}
	if headers == nil || hasSpread(options) || hasSpread(headers) {
		return
	}
	allowOrigin := headerNamed(headers, "access-control-allow-origin")
	var credentials *ast.Node
	if credentialsHeader := headerNamed(headers, "access-control-allow-credentials"); credentialsHeader != nil {
		credentials = unwrap(credentialsHeader.Initializer())
	}
	if allowOrigin == nil || credentials == nil {
		return
	}
	if !secexposure.IsTrue(credentials) && !(ast.IsStringLiteralLike(credentials) && credentials.Text() == "true") {
		return
	}
	originValue := allowOrigin.Initializer()
	if !isOriginEcho(originValue, context, 0) {
		return
	}
	originTexts := append([]string{context.NodeText(unwrap(originValue))}, originAliases(use, context)...)
	for _, site := range []*ast.Node{allowOrigin, use} {
		if exposurecors.UnderDevelopmentGuard(site, context) {
			return
		}
		if slices.ContainsFunc(originTexts, func(originText string) bool {
			return exposurecors.IsAllowlistedOrigin(site, originText, context.Checker)
		}) {
			return
		}
	}
	context.Report(allowOrigin, exposurecors.RuleId, exposurecors.Message, "", nil)
}

// CheckResponseConstruction is checkResponseConstruction of cors-frameworks.ts.
func CheckResponseConstruction(construction *ast.Node, context *model.SecurityRuleContext) {
	if coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(construction.Expression()), "Response", context.Checker) {
		checkResponseInit(argumentOf(construction, 1), construction, context)
	}
}

// `Response.json(body, init)`.
func checkResponseJson(call *ast.Node, context *model.SecurityRuleContext) {
	callee := unwrap(call.Expression())
	if name, ok := secexposure.MethodName(call); !ok || name != "json" || !ast.IsPropertyAccessExpression(callee) {
		return
	}
	if coresyntaxast.IsUnshadowedGlobal(unwrap(callee.Expression()), "Response", context.Checker) {
		checkResponseInit(argumentOf(call, 1), call, context)
	}
}

// CorsFrameworksCheckCall is checkCall of cors-frameworks.ts.
func CorsFrameworksCheckCall(call *ast.Node, context *model.SecurityRuleContext) {
	checkFrameworkCorsCall(call, context)
	checkResponseJson(call, context)
}
