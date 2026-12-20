// Port of lib/security/auth-crypto/file-route-rate-limits.ts.
//
// auth-route-without-rate-limit for file-routed frameworks: the route is the file's location, not a
// registration call. Next route handlers, pages API routes and server actions, Remix and React
// Router actions, SvelteKit endpoints and form actions, and Nuxt server routes.
package requestforgeryupload

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/authcryptoplaintext"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// RouteHandler is a handler and the node a finding sits on (its exported name).
type RouteHandler struct {
	At      *ast.Node
	Handler *ast.Node
	// RoutePath is the file-routed path, when the route is named by its location ("" when absent).
	RoutePath string
}

var writeMethods = map[string]bool{"POST": true, "PUT": true}
var actionExport = map[string]bool{"action": true}
var NextRoute = jsre.MustCompile(`(?:^|\/)app\/((?:.*\/)?)route\.[cm]?[jt]sx?$`, "")
var NextPagesApi = jsre.MustCompile(`(?:^|\/)pages\/api\/(.+)\.[cm]?[jt]sx?$`, "")
var RemixRoute = jsre.MustCompile(`(?:^|\/)app\/routes\/(.+)\.[cm]?[jt]sx?$`, "")
var SvelteKitEndpoint = jsre.MustCompile(`(?:^|\/)src\/routes\/((?:.*\/)?)\+server\.[cm]?[jt]s$`, "")
var svelteKitPage = jsre.MustCompile(`(?:^|\/)src\/routes\/((?:.*\/)?)\+page\.server\.[cm]?[jt]s$`, "")
var NuxtRoute = jsre.MustCompile(`(?:^|\/)server\/(?:api|routes)\/(.+?)(?:\.(get|post|put|patch|delete|head|options))?\.[cm]?[jt]s$`, "")
var nuxtWriteMethods = map[string]bool{"post": true, "put": true}

// `[...nextauth]` and other catch-all routes belong to an auth library's handler.
var catchAllSegment = jsre.MustCompile(`\[\[?\.\.\.`, "")

// Auth libraries and hosted identity services own the credential check and its rate limit.
var authLibrary = jsre.MustCompile(`^(?:next-auth|better-auth|firebase|firebase-admin|@sidebase\/nuxt-auth)(?:\/|$)|^@(?:auth|clerk|supabase|kinde-oss|workos-inc)\/`, "")

// Server action and form action names, in kebab case: `login`, `signIn`, `handleSignUp`,
// `resetPasswordAction`, `loginWithPassword`.
var credentialAction = jsre.MustCompile(`^(?:handle-|submit-|do-)?(?:log-?in|sign-?in|sign-?up|register|forgot-?password|reset-?password|request-?password-?reset|verify-?otp|verify-?code)(?:-(?:user|account|action|form|with-\w+))*$`, "")

// `[token]`, `[teamId]` and `:id` segments are values in the URL, not credential endpoint names.
var twoFactorAfterSegment = jsre.MustCompile(`\]\/(?:2fa|mfa|otp)\/?$`, "i")

// indexFrom is routePath.indexOf(needle, from).
func indexFrom(text string, needle string, from int) int {
	if from > len(text) {
		return -1
	}
	found := strings.Index(text[from:], needle)
	if found < 0 {
		return -1
	}
	return found + from
}

// A `[` up to the first `]` after it. Plain string search keeps a run of unclosed `[` linear.
func replaceDynamicSegments(routePath string) string {
	var result strings.Builder
	position := 0
	for open := indexFrom(routePath, "[", 0); open >= 0; open = indexFrom(routePath, "[", position) {
		close := indexFrom(routePath, "]", open+1)
		if close < 0 {
			break
		}
		result.WriteString(routePath[position:open])
		result.WriteString("-")
		position = close + 1
	}
	result.WriteString(routePath[position:])
	return result.String()
}

// Whether the path ends in a `[...]` segment followed by a two-factor segment.
func endsWithDynamicBeforeTwoFactor(routePath string) bool {
	match := twoFactorAfterSegment.Exec(routePath)
	if match == nil {
		return false
	}
	close := match.Index
	return strings.LastIndex(routePath[:close], "[") > strings.LastIndex(routePath[:close], "]")
}

var twoFactorSegment = jsre.MustCompile(`(?<![a-z])(?:2fa|mfa|otp)(?![a-z])`, "i")
var twoFactorManagement = jsre.MustCompile(`(?<![a-z])(?:2fa|mfa|otp)\/(?:setup|initiate|cancel|enroll|enable|disable|generate)(?![a-z])`, "i")

const bearerTokenReason = "The credential word is only a dynamic path segment, so the URL carries a token rather than accepting a password or code; confirm the token is unguessable and single-purpose."
const twoFactorManagementReason = "This looks like a two-factor management route (setup or a per-resource setting) rather than a code verification; confirm it requires an authenticated session."

// Weaker evidence than a proof that the route is not a credential check, so it only explains. "" is the TS undefined.
func pathContextReason(routePath string) string {
	withoutDynamic := replaceDynamicSegments(routePath)
	if !isCredentialPath(withoutDynamic) {
		return bearerTokenReason
	}
	lastDynamicBeforeTwoFactor := endsWithDynamicBeforeTwoFactor(routePath)
	if twoFactorSegment.Test(routePath) && (twoFactorManagement.Test(routePath) || lastDynamicBeforeTwoFactor) {
		return twoFactorManagementReason
	}
	return ""
}

func isCredentialPath(routePath string) bool {
	return !catchAllSegment.Test(routePath) &&
		(authcryptoplaintext.DirectAuthPath.Test(routePath) || authcryptoplaintext.StandaloneTokenPath.Test(routePath))
}

var camelCaseBoundary = jsre.MustCompile(`([a-z0-9])([A-Z])`, "g")

func isCredentialAction(name string) bool {
	return credentialAction.Test(jskit.ToLowerCase(camelCaseBoundary.Replace(name, func(match *jsre.Match) string {
		return match.Groups[1] + "-" + match.Groups[2]
	})))
}

func hasModifier(node *ast.Node, kind ast.Kind) bool {
	if !ast.CanHaveModifiers(node) {
		return false
	}
	modifiers := node.Modifiers()
	if modifiers == nil {
		return false
	}
	for _, modifier := range modifiers.Nodes {
		if !tsx.IsReparsed(modifier) && modifier.Kind == kind {
			return true
		}
	}
	return false
}

func importsAuthLibrary(source *ast.SourceFile) bool {
	for _, statement := range tsx.Statements(source.AsNode()) {
		if ast.IsImportDeclaration(statement) &&
			ast.IsStringLiteral(statement.ModuleSpecifier()) &&
			authLibrary.Test(statement.ModuleSpecifier().Text()) {
			return true
		}
	}
	return false
}

// NamedExports is `export async function POST`, `export const POST = ...`, by exported name.
func NamedExports(source *ast.SourceFile, names map[string]bool) []RouteHandler {
	var handlers []RouteHandler
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !hasModifier(statement, ast.KindExportKeyword) {
			continue
		}
		if ast.IsFunctionDeclaration(statement) && statement.Name() != nil && names[statement.Name().Text()] {
			handlers = append(handlers, RouteHandler{At: statement.Name(), Handler: statement})
		}
		if !ast.IsVariableStatement(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if ast.IsIdentifier(declaration.Name()) && names[declaration.Name().Text()] {
				handlers = append(handlers, RouteHandler{At: declaration.Name(), Handler: declaration})
			}
		}
	}
	return handlers
}

// DefaultExport is `export default function handler(...)` and `export default defineEventHandler(...)`.
func DefaultExport(source *ast.SourceFile) []RouteHandler {
	for _, statement := range tsx.Statements(source.AsNode()) {
		if ast.IsExportAssignment(statement) && !statement.AsExportAssignment().IsExportEquals {
			expression := tsx.Unreparse(statement.Expression())
			return []RouteHandler{{At: expression, Handler: expression}}
		}
		if ast.IsFunctionDeclaration(statement) &&
			hasModifier(statement, ast.KindExportKeyword) &&
			hasModifier(statement, ast.KindDefaultKeyword) {
			at := statement.Name()
			if at == nil {
				at = statement
			}
			return []RouteHandler{{At: at, Handler: statement}}
		}
	}
	return []RouteHandler{}
}

func HasUseServer(statements []*ast.Node) bool {
	for _, statement := range statements {
		if !ast.IsExpressionStatement(statement) || !ast.IsStringLiteral(tsx.Unreparse(statement.Expression())) {
			return false
		}
		if tsx.Unreparse(statement.Expression()).Text() == "use server" {
			return true
		}
	}
	return false
}

// Server actions named like a credential step: exports of a 'use server' file, and functions whose
// own body starts with 'use server'.
func serverActions(source *ast.SourceFile) []RouteHandler {
	if !strings.Contains(source.Text(), "use server") {
		return []RouteHandler{}
	}
	fileActions := HasUseServer(tsx.Statements(source.AsNode()))
	handlers := []RouteHandler{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		var named *ast.Node
		if ast.IsFunctionDeclaration(node) {
			named = node.Name()
		}
		var variable *ast.Node
		if ast.IsArrowFunction(node) || ast.IsFunctionExpression(node) {
			variable = tsx.Parent(node)
		}
		name := named
		if name == nil && variable != nil && ast.IsVariableDeclaration(variable) {
			name = variable.Name()
		}
		if name != nil && ast.IsIdentifier(name) && isCredentialAction(name.Text()) && isServerAction(node, fileActions) {
			handlers = append(handlers, RouteHandler{At: name, Handler: node})
		}
		tsx.ForEachChild(node, visit)
	}
	visit(source.AsNode())
	return handlers
}

func isServerAction(function *ast.Node, fileActions bool) bool {
	if !ast.IsFunctionLike(function) || function.Body() == nil {
		return false
	}
	body := function.Body()
	if ast.IsBlock(body) && HasUseServer(tsx.Statements(body)) {
		return true
	}
	if !fileActions || !hasModifier(function, ast.KindAsyncKeyword) {
		return false
	}
	if ast.IsFunctionDeclaration(function) {
		return hasModifier(function, ast.KindExportKeyword)
	}
	var statement *ast.Node
	if declaration := tsx.Parent(function); declaration != nil {
		if list := tsx.Parent(declaration); list != nil {
			statement = tsx.Parent(list)
		}
	}
	return statement != nil && ast.IsVariableStatement(statement) && hasModifier(statement, ast.KindExportKeyword)
}

// SvelteKit `export const actions = { login: ..., default: ... }`: every action of a credential
// page, and credential-named actions of any page.
func svelteKitActions(source *ast.SourceFile, pageIsCredential bool) []RouteHandler {
	handlers := []RouteHandler{}
	for _, export := range NamedExports(source, map[string]bool{"actions": true}) {
		var object *ast.Node
		if ast.IsVariableDeclaration(export.Handler) {
			object = sharedmisc.UnwrapExpression(export.Handler.Initializer())
		}
		if object == nil || !ast.IsObjectLiteralExpression(object) {
			if pageIsCredential {
				handlers = append(handlers, RouteHandler{At: export.At, Handler: export.Handler})
			}
			continue
		}
		for _, property := range object.Properties() {
			name := property.Name()
			if name == nil || !(ast.IsIdentifier(name) || ast.IsStringLiteral(name)) {
				continue
			}
			if pageIsCredential || isCredentialAction(name.Text()) {
				handlers = append(handlers, RouteHandler{At: name, Handler: property})
			}
		}
	}
	return handlers
}

func withRoutePath(routes []RouteHandler, routePath string) []RouteHandler {
	located := make([]RouteHandler, 0, len(routes))
	for _, route := range routes {
		route.RoutePath = routePath
		located = append(located, route)
	}
	return located
}

func routeHandlers(source *ast.SourceFile, path string) []RouteHandler {
	handlers := serverActions(source)
	if next := NextRoute.Exec(path); next != nil {
		next1, _ := next.Group(1)
		if isCredentialPath(next1) {
			handlers = append(handlers, withRoutePath(NamedExports(source, writeMethods), next1)...)
		}
	}
	if pages := NextPagesApi.Exec(path); pages != nil {
		pages1, _ := pages.Group(1)
		if isCredentialPath(pages1) {
			handlers = append(handlers, withRoutePath(DefaultExport(source), pages1)...)
		}
	}
	if remix := RemixRoute.Exec(path); remix != nil {
		remix1, _ := remix.Group(1)
		if isCredentialPath(strings.ReplaceAll(remix1, ".", "/")) {
			handlers = append(handlers, withRoutePath(NamedExports(source, actionExport), remix1)...)
		}
	}
	if endpoint := SvelteKitEndpoint.Exec(path); endpoint != nil {
		endpoint1, _ := endpoint.Group(1)
		if isCredentialPath(endpoint1) {
			handlers = append(handlers, withRoutePath(NamedExports(source, writeMethods), endpoint1)...)
		}
	}
	if page := svelteKitPage.Exec(path); page != nil {
		page1, _ := page.Group(1)
		if !catchAllSegment.Test(page1) {
			handlers = append(handlers, svelteKitActions(source, isCredentialPath(page1))...)
		}
	}
	if nuxt := NuxtRoute.Exec(path); nuxt != nil {
		nuxt1, _ := nuxt.Group(1)
		nuxt2, _ := nuxt.Group(2)
		if (nuxt2 == "" || nuxtWriteMethods[nuxt2]) && isCredentialPath(nuxt1) {
			handlers = append(handlers, DefaultExport(source)...)
		}
	}
	return handlers
}

// `export default handler` and `export const POST = handler`: the handler declared elsewhere in the
// file.
func referencedHandler(handler *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	value := handler
	if ast.IsVariableDeclaration(handler) {
		value = tsx.Unreparse(handler.Initializer())
	}
	if value == nil || !ast.IsIdentifier(value) {
		return nil
	}
	if symbol := context.Checker.GetSymbolAtLocation(value); symbol != nil {
		return symbol.ValueDeclaration
	}
	return nil
}

func isLimited(handler *ast.Node, context *model.SecurityRuleContext) bool {
	holder := injection.CheckerHolder{Checker: context.Checker}
	if authcryptoplaintext.CallsLimiter(handler, holder) {
		return true
	}
	referenced := referencedHandler(handler, context)
	return referenced != nil && authcryptoplaintext.CallsLimiter(referenced, holder)
}

func CheckFileRoutes(source *ast.Node, context *model.SecurityRuleContext) {
	if !ast.IsSourceFile(source) || source.AsSourceFile().IsDeclarationFile ||
		authcryptoplaintext.IsRegisteredTest(context.FS(), source.AsSourceFile()) {
		return
	}
	handlers := routeHandlers(source.AsSourceFile(), authcryptoplaintext.ScopedPath(context.FS(), source.AsSourceFile()))
	if len(handlers) == 0 || importsAuthLibrary(source.AsSourceFile()) {
		return
	}
	for _, route := range handlers {
		if isLimited(route.Handler, context) {
			continue
		}
		routeNodes := []*ast.Node{route.Handler}
		if referenced := referencedHandler(route.Handler, context); referenced != nil {
			routeNodes = append(routeNodes, referenced)
		}
		pathReason := ""
		if route.RoutePath != "" {
			pathReason = pathContextReason(route.RoutePath)
			if pathReason == "" {
				pathReason = authcryptoplaintext.TokenExchangeReasonFor(replaceDynamicSegments(route.RoutePath), routeNodes)
			}
		}
		authcryptoplaintext.ReportUnlimited(route.At, context, authcryptoplaintext.UnlimitedReportOptions{
			FrameworkRoute: true,
			PathReason:     pathReason,
			Handlers:       routeNodes,
		})
	}
}
