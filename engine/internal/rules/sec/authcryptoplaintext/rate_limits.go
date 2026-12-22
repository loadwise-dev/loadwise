// Port of lib/security/auth-crypto/rate-limits.ts.
//
// auth-route-without-rate-limit: a credential endpoint is registered with no rate limiter in sight.
package authcryptoplaintext

import (
	"encoding/json"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const rateLimitsRuleId = "auth-route-without-rate-limit"
const rateLimitsMessage = "This login or credential endpoint has no rate limit, so attackers can try passwords and one-time codes without end (brute force, credential stuffing). Limit attempts per IP and per account with express-rate-limit, @nestjs/throttler, @fastify/rate-limit, @upstash/ratelimit or @adonisjs/limiter. A limit enforced by a gateway, proxy or edge firewall is fine: dismiss this with a review comment."
const elsewhereReason = "A rate-limit package is used in a module this route is connected to by imports; confirm it covers this route (a gateway or proxy limit is also fine)."
const setupRegistrationReason = "A public setup registration is normally closed by the application guard once the first account exists; confirm the guard does so."
const conditionalLimiterReason = "A rate limiter covers this route only when a condition holds; confirm it is installed wherever the route is served (a gateway or proxy limit is also fine)."
const uncoveredLimiterReason = "A rate limiter is applied on the way to this route, but after the route or its router is registered, or on another path; confirm the route passes through a limiter (a gateway or proxy limit is also fine)."
const otherReceiverReason = "A rate limiter is applied to another app or router in this file; confirm this route passes through it (a gateway or proxy limit is also fine)."

// Adonis applies route and group middleware by chaining: `router.post(...).use(throttle)`.
var chainedMiddlewareMethods = map[string]bool{"use": true, "middleware": true}

// Router mounts followed upwards from a route's router to an app that applies a limiter.

var credentialPath = jsre.MustCompile(`(?<![a-z])(?:login|sign-?in|auth\/token|token|register|sign-?up|forgot-?password|reset-?password|password\/reset|verify-otp|otp|2fa|mfa)(?![a-z])`, "i")

// A Nest handler on a compound `...-token` segment (`queue-token`) is a credential exchange only
// when it takes input; `/token` and `/auth/token` always are.
var StandaloneTokenPath = jsre.MustCompile(`(?<![a-z-])token(?![a-z])`, "i")

const tokenExchangeReason = "This route exchanges a token, code or secret the application issued rather than accepting a password or a short code; confirm the credential it takes is single-use or high-entropy."

// A token route that takes a password (an OAuth password grant) can still be brute forced.
var passwordInput = jsre.MustCompile(`pass(?:word|wd|phrase)`, "i")
var registrationMethods = map[string]bool{"post": true, "put": true, "all": true}
var nestMethodDecorators = map[string]bool{"Post": true, "Put": true, "All": true}

// Receivers that send requests rather than register routes.
var clientReceiver = jsre.MustCompile(`^(?:axios|https?|\w*client|api|request|agent|fetch|got|ky|superagent|supertest|cy|page|session)$`, "i")
var dataArgument = jsre.MustCompile(`^(?:body|data|payload|credentials|creds|params|form|user|dto)$`, "i")
var registeredTestSource = jsre.MustCompile(`(?:\.(?:test|spec)\.[cm]?[jt]sx?$|(?:^|\/)__tests__\/)`, "")
var nestGuardDecorator = jsre.MustCompile(`^@(?:Throttle\b|UseGuards\([^)]*(?:Throttl|RateLimit|Limiter))`, "")

func isHandler(argument *ast.Node) bool {
	node := sharedmisc.UnwrapExpression(argument)
	if ast.IsArrowFunction(node) || ast.IsFunctionExpression(node) || ast.IsPropertyAccessExpression(node) {
		return true
	}
	if _, _, isTuple := controllerTuple(node); isTuple {
		return true
	}
	return ast.IsIdentifier(node) && !dataArgument.Test(node.Text())
}

// Adonis `[SessionController, 'store']`, where the controller is a class or a lazy
// `() => import('#controllers/session_controller')`.
func controllerTuple(node *ast.Node) (controller *ast.Node, method string, ok bool) {
	if node == nil || !ast.IsArrayLiteralExpression(node) || len(node.Elements()) != 2 {
		return nil, "", false
	}
	elements := node.Elements()
	if !ast.IsIdentifier(elements[0]) || !ast.IsStringLiteralLike(elements[1]) {
		return nil, "", false
	}
	return elements[0], elements[1].Text(), true
}

func isDynamicImport(node *ast.Node) bool {
	return ast.IsCallExpression(node) && node.Expression().Kind == ast.KindImportKeyword
}

func defaultExportedClass(source *ast.Node) *ast.Node {
	for _, statement := range tsx.Statements(source) {
		if !ast.IsClassDeclaration(statement) || statement.Modifiers() == nil {
			continue
		}
		for _, modifier := range statement.Modifiers().Nodes {
			if modifier.Kind == ast.KindDefaultKeyword {
				return statement
			}
		}
	}
	return nil
}

func controllerClass(controller *ast.Node, typeChecker *checker.Checker) *ast.Node {
	declaration := injection.ReceiverDeclaration(controller, typeChecker)
	if declaration == nil {
		return nil
	}
	if ast.IsClassDeclaration(declaration) {
		return declaration
	}
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return nil
	}
	lazy := sharedmisc.UnwrapExpression(declaration.Initializer())
	var body *ast.Node
	if ast.IsArrowFunction(lazy) && !ast.IsBlock(lazy.Body()) {
		body = sharedmisc.UnwrapExpression(lazy.Body())
	}
	if body == nil || !isDynamicImport(body) || len(tsx.Arguments(body)) == 0 {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(tsx.Arguments(body)[0])
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	module := symbol.Declarations[0]
	if module != nil && ast.IsSourceFile(module) {
		return defaultExportedClass(module)
	}
	return nil
}

// The method an Adonis controller tuple names, when its class resolves.
func controllerMethod(handler *ast.Node, typeChecker *checker.Checker) *ast.Node {
	controller, method, isTuple := controllerTuple(sharedmisc.UnwrapExpression(handler))
	if !isTuple {
		return nil
	}
	classNode := controllerClass(controller, typeChecker)
	if classNode == nil || !ast.IsClassDeclaration(classNode) {
		return nil
	}
	for _, member := range classNode.Members() {
		if ast.IsMethodDeclaration(member) && ast.IsIdentifier(member.Name()) && member.Name().Text() == method {
			return member
		}
	}
	return nil
}

// CallsLimiter: a call inside `node` that runs a limiter: `ratelimit.limit(ip)`, `limiter.penalize(key, ...)`,
// `await checkRateLimit(request)`. Constructing a limiter with `new` enforces nothing.
func CallsLimiter(node *ast.Node, context injection.CheckerHolder) bool {
	if ast.IsCallExpression(node) && injection.IsLimiter(node.Expression(), context, 0) {
		return true
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return CallsLimiter(child, context) })
}

// `router.post(...).as('login').use(throttle)`: a limiter chained onto the call.
func chainedLimiter(call *ast.Node, context injection.CheckerHolder) bool {
	current := call
	for {
		access := tsx.Parent(current)
		if access == nil || !ast.IsPropertyAccessExpression(access) || !slotIs(access.Expression(), current) {
			return false
		}
		outer := tsx.Parent(access)
		if outer == nil || !ast.IsCallExpression(outer) || !slotIs(outer.Expression(), access) {
			return false
		}
		if chainedMiddlewareMethods[access.Name().Text()] {
			for _, argument := range tsx.Arguments(outer) {
				if injection.IsLimiter(argument, context, 0) {
					return true
				}
			}
		}
		current = outer
	}
}

// `router` from `@adonisjs/core/services/router`, whatever the handler's shape.
func isAdonisRouter(receiver *ast.Node, typeChecker *checker.Checker) bool {
	binding := securitybindings.ImportedFrom(sharedmisc.UnwrapExpression(receiver), typeChecker)
	return binding != nil && strings.HasPrefix(binding.Module, "@adonisjs/")
}

// The route call or a `router.group(() => { ... })` around it chains a limiter.
func routeChainLimited(call *ast.Node, context injection.CheckerHolder) bool {
	if chainedLimiter(call, context) {
		return true
	}
	for node := tsx.Parent(call); node != nil; node = tsx.Parent(node) {
		if !ast.IsArrowFunction(node) && !ast.IsFunctionExpression(node) {
			continue
		}
		group := tsx.Parent(node)
		if group == nil || !ast.IsCallExpression(group) {
			continue
		}
		if method, _ := secexposure.MethodName(group); method == "group" && chainedLimiter(group, context) {
			return true
		}
	}
	return false
}

// receiverName returns "" where the TypeScript returns undefined.
func receiverName(receiver *ast.Node) string {
	node := sharedmisc.UnwrapExpression(receiver)
	if ast.IsIdentifier(node) {
		return node.Text()
	}
	if ast.IsPropertyAccessExpression(node) {
		return node.Name().Text()
	}
	return ""
}

// pathOf: ok is false where the TypeScript returns undefined. argument may be nil.
func pathOf(argument *ast.Node) (path string, ok bool) {
	node := sharedmisc.UnwrapExpression(argument)
	if node != nil && ast.IsStringLiteralLike(node) {
		return node.Text(), true
	}
	return "", false
}

// routeRegistration is { path, handlers, receiver } of `app.post('/login', ...)` or `router.route('/login').post(...)`.
// Path is "" for undefined, which the only reader treats like an empty path.
type routeRegistrationResult struct {
	path     string
	handlers []*ast.Node
	receiver *ast.Node
}

// routeRegistration returns nil where the TypeScript returns undefined.
func routeRegistration(call *ast.Node, context *model.SecurityRuleContext) *routeRegistrationResult {
	method, hasMethod := secexposure.MethodName(call)
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !hasMethod || method == "" || !registrationMethods[method] || !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	arguments := tsx.Arguments(call)
	if ast.IsCallExpression(receiver) {
		routeCallee := sharedmisc.UnwrapExpression(receiver.Expression())
		if name, _ := secexposure.MethodName(receiver); name != "route" || !ast.IsPropertyAccessExpression(routeCallee) {
			return nil
		}
		path, _ := pathOf(argumentAt(tsx.Arguments(receiver), 0))
		return &routeRegistrationResult{path: path, handlers: append([]*ast.Node{}, arguments...), receiver: routeCallee.Expression()}
	}
	name := receiverName(receiver)
	if name == "" || clientReceiver.Test(name) {
		return nil
	}
	if binding := securitybindings.ImportedFrom(receiver, context.Checker); binding != nil && binding.Module == "axios" {
		return nil
	}
	path, _ := pathOf(argumentAt(arguments, 0))
	handlers := []*ast.Node{}
	if len(arguments) > 1 {
		handlers = append(handlers, arguments[1:]...)
	}
	return &routeRegistrationResult{path: path, handlers: handlers, receiver: receiver}
}

// hasTrustedBindings is `context.policy?.security?.trustedBindings?.length` as a condition.
func hasTrustedBindings(context *model.SecurityRuleContext) bool {
	var security struct {
		TrustedBindings []json.RawMessage `json:"trustedBindings"`
	}
	return context.Scan.Policy.Decode("security", &security) && len(security.TrustedBindings) > 0
}

func checkRoute(call *ast.Node, context *model.SecurityRuleContext) {
	registration := routeRegistration(call, context)
	if registration == nil || registration.path == "" || !credentialPath.Test(registration.path) {
		return
	}
	handlers := registration.handlers
	holder := injection.CheckerHolder{Checker: context.Checker}
	if len(handlers) == 0 || !isHandler(handlers[len(handlers)-1]) {
		return
	}
	for _, handler := range handlers {
		if injection.IsLimiter(handler, holder, 0) {
			return
		}
	}
	if routeChainLimited(call, holder) {
		return
	}
	handler := handlers[len(handlers)-1]
	_, _, controllerRoute := controllerTuple(sharedmisc.UnwrapExpression(handler))
	adonisRoute := controllerRoute || isAdonisRouter(registration.receiver, context.Checker)
	var method *ast.Node
	if controllerRoute {
		method = controllerMethod(handler, context.Checker)
	}
	if method != nil && method.Body() != nil && CallsLimiter(method.Body(), holder) {
		return
	}
	var binding *model.TrustedSecurityBinding
	if hasTrustedBindings(context) && !ast.IsOptionalChain(call) {
		for _, candidate := range handlers[:len(handlers)-1] {
			binding = securitybindings.TrustedBindingAt(candidate, model.TrustedBindingUseAuthRouteMiddleware, context)
			if binding != nil {
				break
			}
		}
	}
	routeMessage := securitybindings.WithBindingGuidance(
		rateLimitsMessage,
		binding,
		"is registered before the credential handler. Verify that it limits attempts for this route.",
	)
	reportedHandlers := handlers
	if method != nil {
		reportedHandlers = append(append([]*ast.Node{}, handlers...), method)
	}
	ReportUnlimited(call, context, UnlimitedReportOptions{
		Receiver:       injection.ReceiverDeclaration(registration.receiver, context.Checker),
		RoutePath:      registration.path,
		RouteMessage:   routeMessage,
		FrameworkRoute: adonisRoute,
		PathReason:     TokenExchangeReasonFor(registration.path, reportedHandlers),
		Handlers:       reportedHandlers,
	})
}

// TokenExchangeReasonFor: passwords, logins, reset requests and short codes can be guessed; a token route that takes
// none of them exchanges a credential the application issued. "" is the TypeScript's undefined.
func TokenExchangeReasonFor(routePath string, handlers []*ast.Node) string {
	if !credentialPath.Test(routePath) || DirectAuthPath.Test(routePath) {
		return ""
	}
	for _, handler := range handlers {
		if passwordInput.Test(nodeText(handler)) {
			return ""
		}
	}
	return tokenExchangeReason
}

// UnlimitedReportOptions: Receiver is nil when undefined; RoutePath, RouteMessage and PathReason are "" when
// undefined (RouteMessage defaults to the rule message); Handlers is nil when undefined.
//
// Silent when the route's own app or router applies a limiter. A limiter applied in another file
// cannot be tied to this route's app, so the text scan of those files still accepts it; one applied
// in this file covers something else. A Nest route has no receiver, and a global throttler guard
// covers every controller. A limit in framework middleware covers every file-routed or Adonis route.
type UnlimitedReportOptions struct {
	Receiver *ast.Node
	// The route's path on `receiver`, which a path-scoped limiter can cover.
	RoutePath      string
	RouteMessage   string
	FrameworkRoute bool
	PathReason     string
	// The route's middleware and handler, searched for a credential check that confirms the finding.
	Handlers []*ast.Node
}

// ReportUnlimited: the TypeScript's options parameter defaults to `{}`; pass the zero UnlimitedReportOptions.
func ReportUnlimited(node *ast.Node, context *model.SecurityRuleContext, options UnlimitedReportOptions) {
	receiver := options.Receiver
	routeMessage := options.RouteMessage
	if routeMessage == "" {
		routeMessage = rateLimitsMessage
	}
	if options.FrameworkRoute && injection.FrameworkMiddlewareLimited(context.Program.TS) {
		return
	}
	summary := injection.SummarizeProgram(context.Program.TS)
	coverage := injection.Coverage("")
	if receiver != nil {
		coverage = injection.LimitedReceiver(summary, receiver, node, options.RoutePath, 0)
	}
	if coverage == injection.CoverageCovered {
		return
	}
	if receiver == nil && summary.NestAppLimited {
		return
	}
	fileName := ast.GetSourceFileOfNode(node).FileName()
	limiterMissesRoute := receiver != nil && coverage == "" && injection.ChainAppliesLimiter(summary, receiver, 0)
	if coverage != injection.CoverageConditional && !limiterMissesRoute {
		for _, file := range summary.AppliedFiles.Values() {
			if receiver == nil || file != fileName {
				return
			}
		}
	}
	// Decided from the evidence alone; the settings keep a finding with a remaining reason contextual.
	details := confirmedDetails(options.Handlers, context)
	switch {
	case coverage == injection.CoverageConditional:
		context.Report(node, rateLimitsRuleId, routeMessage, conditionalLimiterReason, details)
	case limiterMissesRoute:
		context.Report(node, rateLimitsRuleId, routeMessage, uncoveredLimiterReason, details)
	case summary.AppliedFiles.Has(fileName) || injection.AppliedInFile(summary, fileName):
		context.Report(node, rateLimitsRuleId, routeMessage, otherReceiverReason, details)
	case injection.LimiterIsConnected(summary, fileName):
		context.Report(node, rateLimitsRuleId, routeMessage, elsewhereReason, details)
	case isSetupRegistration(node, context.Checker):
		context.Report(
			node,
			rateLimitsRuleId,
			"This registration endpoint has no visible rate limiter. Verify that it closes after initial setup.",
			setupRegistrationReason,
			details,
		)
	default:
		context.Report(node, rateLimitsRuleId, routeMessage, options.PathReason, details)
	}
}

// A handler that verifies the submitted credentials is a brute-force target, so the finding is confirmed. Nil is the
// TypeScript's undefined.
func confirmedDetails(handlers []*ast.Node, context *model.SecurityRuleContext) *rule.Object {
	if handlers == nil {
		return nil
	}
	verifier, found := secexposure.CredentialVerifier(handlers, context.Checker)
	if !found || verifier == "" {
		return nil
	}
	return rule.NewObject().
		Set("confidence", "confirmed").
		Set("confidenceReason", "The handler verifies the submitted credentials ("+verifier+") and no rate limiter covers the route.")
}

func decoratorsOf(node *ast.Node) []*ast.Node {
	if ast.CanHaveDecorators(node) {
		return node.Decorators()
	}
	return nil
}

var setupPath = jsre.MustCompile(`(?:^|[-/])(?:sign-?up|register)\/?$`, "i")

func isSetupRegistration(node *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(node) || !ast.IsDecorator(tsx.Parent(node)) {
		return false
	}
	path, _ := pathOf(argumentAt(tsx.Arguments(node), 0))
	if !setupPath.Test(path) {
		return false
	}
	for _, decorator := range decoratorsOf(tsx.Parent(tsx.Parent(node))) {
		expression := decorator.Expression()
		if !ast.IsCallExpression(expression) {
			continue
		}
		binding := securitybindings.ImportedFrom(expression.Expression(), typeChecker)
		if binding == nil || binding.Exported == nil || *binding.Exported != "Authenticated" {
			continue
		}
		options := sharedmisc.UnwrapExpression(argumentAt(tsx.Arguments(expression), 0))
		if options == nil || !ast.IsObjectLiteralExpression(options) {
			continue
		}
		public, _ := secexposure.EffectiveDataProperty(options, "public")
		setup, _ := secexposure.EffectiveDataProperty(options, "setup")
		if public != nil && secexposure.IsTrue(public.Value) && setup != nil && secexposure.IsTrue(setup.Value) {
			return true
		}
	}
	return false
}

func hasNestLimiter(node *ast.Node) bool {
	for _, decorator := range decoratorsOf(node) {
		if nestGuardDecorator.Test(nodeText(decorator)) {
			return true
		}
	}
	return false
}

func controllerPath(classNode *ast.Node) string {
	for _, decorator := range decoratorsOf(classNode) {
		expression := decorator.Expression()
		if ast.IsCallExpression(expression) && ast.IsIdentifier(expression.Expression()) && expression.Expression().Text() == "Controller" {
			path, _ := pathOf(argumentAt(tsx.Arguments(expression), 0))
			return path
		}
	}
	return ""
}

var bodyLimiterCall = jsre.MustCompilePredicate(`\b\w*(?:rateLimit|throttl)\w*\s*\(`, `\b(?:(?!rateLimit|throttl)\w)*(?:rateLimit|throttl)(?=(\w*))\1\s*\(`, "i")
var nestPermissionDecorator = jsre.MustCompile(`^@(?:RequirePermissions|Permissions|Roles)\b`, "")

// DirectAuthPath is directAuthPath of rate-limits.ts.
var DirectAuthPath = jsre.MustCompile(`(?<![a-z])(?:login|sign-?in|register|sign-?up|forgot-?password|reset-?password|password\/reset|verify-otp|otp|2fa|mfa)(?![a-z])`, "i")

func hasPermissionDecorator(node *ast.Node) bool {
	for _, decorator := range decoratorsOf(node) {
		if nestPermissionDecorator.Test(nodeText(decorator)) {
			return true
		}
	}
	return false
}

func isNestCredentialPath(fullPath string, method *ast.Node) bool {
	if !credentialPath.Test(fullPath) {
		return false
	}
	return DirectAuthPath.Test(fullPath) || StandaloneTokenPath.Test(fullPath) || len(tsx.Parameters(method)) > 0
}

// `@Post('login')` on a controller method.
func checkNestRoute(call *ast.Node, context *model.SecurityRuleContext) {
	decorator := tsx.Parent(call)
	method := tsx.Parent(decorator)
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsIdentifier(callee) || !nestMethodDecorators[callee.Text()] {
		return
	}
	binding := securitybindings.ImportedFrom(callee, context.Checker)
	if binding == nil || binding.Module != "@nestjs/common" || !ast.IsMethodDeclaration(method) {
		return
	}
	classNode := tsx.Parent(method)
	routePath, _ := pathOf(argumentAt(tsx.Arguments(call), 0))
	fullPath := controllerPath(classNode) + "/" + routePath
	if !isNestCredentialPath(fullPath, method) || hasNestLimiter(method) || hasNestLimiter(classNode) {
		return
	}
	if method.Body() != nil && bodyLimiterCall.Test(nodeText(method.Body())) {
		return
	}
	if !DirectAuthPath.Test(fullPath) && (hasPermissionDecorator(method) || hasPermissionDecorator(classNode)) {
		context.Report(
			call,
			rateLimitsRuleId,
			rateLimitsMessage,
			"This endpoint requires authenticated permissions rather than accepting unauthenticated credentials.",
			nil,
		)
		return
	}
	ReportUnlimited(call, context, UnlimitedReportOptions{
		Handlers:   []*ast.Node{method},
		PathReason: TokenExchangeReasonFor(fullPath, []*ast.Node{method}),
	})
}

// ScopedPath: the file's path relative to its project, with forward slashes. It reads the file system through
// workspaceScopedPath.
func ScopedPath(fileSystem vfs.FS, source *ast.SourceFile) string {
	return system.NormalizeSlashes(sharedmisc.WorkspaceScopedPath(fileSystem, source.FileName(), func(file string) string {
		return requestnode.TestRelativePath(fileSystem, file)
	}))
}

func IsRegisteredTest(fileSystem vfs.FS, source *ast.SourceFile) bool {
	return registeredTestSource.Test(ScopedPath(fileSystem, source))
}

// registeredTestFiles is the `registeredTestFiles` WeakMap keyed by the analysis context: one analysed file.
var registeredTestFiles = rule.NewKey[*bool]("authcryptoplaintext.registeredTestFiles")

// Asked once per analysed file rather than per call. Keyed by the analysis, not the SourceFile:
// package boundaries can move between watch refreshes that reuse the SourceFile.
func isRegisteredTestFile(context *model.SecurityRuleContext) bool {
	known := registeredTestFiles.InFile(context.Context, func() *bool {
		isTest := IsRegisteredTest(context.FS(), context.File)
		return &isTest
	})
	return *known
}

// RateLimitsCheckCall is checkCall of rate-limits.ts (Namespace.checkCall).
func RateLimitsCheckCall(call *ast.Node, context *model.SecurityRuleContext) {
	if isRegisteredTestFile(context) {
		return
	}
	if parent := tsx.Parent(call); parent != nil && ast.IsDecorator(parent) {
		checkNestRoute(call, context)
	} else {
		checkRoute(call, context)
	}
}

// RateLimitsIsLimiter is isLimiter of rate-limits.ts (Namespace.isLimiter, re-exported from rate-limit-coverage.ts).
func RateLimitsIsLimiter(expression *ast.Node, context injection.CheckerHolder, depth int) bool {
	return injection.IsLimiter(expression, context, depth)
}
