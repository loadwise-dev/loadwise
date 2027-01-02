// secret-in-url-query: a credential is read from, or sent in, a URL query string.
package exposureprototype

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/request"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// UrlSecretsNamespace holds the URL secret checks. Every file of this package has its own table, so the name carries
// the file stem. Registered in register.go.
var UrlSecretsNamespace model.SecurityCheckModule

const urlSecretsRuleId = "secret-in-url-query"
const urlSecretsMessage = "A credential is passed in a URL query string, so it ends up in access logs, browser history and the Referer header. Send it in a header or the request body."
const linkTokenReason = "Single-use link tokens (reset, verify, invite, unsubscribe) are normally carried in the URL. Confirm this is not a long-lived credential."
const browserLinkMessage = "A query token in a download or authorization handler can leak through logs and browser history. Use a narrowly scoped, short-lived token if a link is required."
const thirdPartyReason = "Some third-party APIs (for example Google Maps or the Meta Graph API) document their key in the query string. Restrict the key to your domain or IP."
const scopedLinkReason = "The handler checks a download purpose or looks up a resource-bound link with an expiry setting. Confirm that the token is short-lived and narrowly scoped."

// Compared after lower-casing and dropping `_` and `-`, so `api_key`, `apiKey` and `api-key` match
// alike.
var credentialNames = map[string]bool{
	"password":     true,
	"passwd":       true,
	"pwd":          true,
	"secret":       true,
	"clientsecret": true,
	"apikey":       true,
	"accesstoken":  true,
	"authtoken":    true,
	"token":        true,
}

// Names that mean a long-lived credential wherever they appear. `token` and `access_token` are left out: emailed links,
// signed downloads and several public APIs carry short-lived or documented ones in the URL. `pwd` is also a folder.
var durableCredentialNames = map[string]bool{"password": true, "passwd": true, "clientsecret": true, "apikey": true}

// Values that are not secret whatever the parameter is called: publishable keys, redacted text, a flag about the
// credential, and the client secret a payment provider issues for one payment.
var notSecretValue = jsre.MustCompile(`publi[cs]|anon|demo|mask|redact|intent|payment|checkout|stripe`, "i")
var flagValue = jsre.MustCompile(`^!|^Boolean\(|(?:^|\W)(?:has|is|show|use|needs?|requires?)[A-Z]`, "")

// confirmedDurable is the details of a report whose parameter name proves the credential long-lived, nil otherwise.
func confirmedDurable(credentialName string) *rule.Object {
	if !durableCredentialNames[normalize(credentialName)] {
		return nil
	}
	return rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.DurableSecretInURL)
}

var linkTokenHandlerPattern = jsre.MustCompile(`reset|verif|confirm|invit|unsubscribe|activat|magic|redeem`, "i")
var expiryNames = map[string]bool{"expires": true, "expiry": true, "exp": true}
var bodyMethods = map[string]bool{"post": true, "put": true, "patch": true, "postForm": true, "putForm": true, "patchForm": true}
var requestFunctions = map[string]bool{
	"fetch": true, "axios": true, "got": true, "ky": true, "get": true,
	"post": true, "put": true, "patch": true, "postForm": true, "putForm": true, "patchForm": true,
	"delete": true, "head": true, "request": true,
}
var thirdPartyHostPattern = jsre.MustCompile(
	`googleapis\.com|maps\.google|mapbox\.com|openweathermap\.org|graph\.(?:facebook|instagram)\.com|graph\.threads\.net`, "i")
var queryNamePattern = jsre.MustCompile(`[?&]([\w-]+)=$`, "")
var searchParamsReaders = map[string]bool{"get": true, "getAll": true}

const maxQueryAliasDepth = 6

var expressMethods = map[string]bool{"use": true, "all": true, "get": true, "post": true, "put": true, "patch": true, "delete": true, "head": true, "options": true}
var authorizeRoute = jsre.MustCompile(`(?:^|\/)authorize\/?$`, "i")

// annotatedQueryRequest is `{ fields: { query: { taint: 'whole' } } }`; a fresh value per call keeps the maps unshared.
func annotatedQueryRequest() *model.TaintField {
	fields := jskit.NewMap[string, *model.TaintField]()
	fields.Set("query", &model.TaintField{Taint: model.TaintKindWhole})
	return &model.TaintField{TaintContainer: model.TaintContainer{Fields: fields}}
}

// koaQueryRequest is `{ fields: { ...annotatedQueryRequest.fields, request: annotatedQueryRequest } }`.
func koaQueryRequest() *model.TaintField {
	fields := jskit.NewMap[string, *model.TaintField]()
	fields.Set("query", &model.TaintField{Taint: model.TaintKindWhole})
	fields.Set("request", annotatedQueryRequest())
	return &model.TaintField{TaintContainer: model.TaintContainer{Fields: fields}}
}

// nameSeparators is built once: normalize runs for every property access, and each new replacer allocates a 6 KB table.
var nameSeparators = strings.NewReplacer("_", "", "-", "")

func normalize(name string) string {
	return nameSeparators.Replace(jskit.ToLowerCase(name))
}

func isCredentialName(name string) bool {
	return credentialNames[normalize(name)]
}

// Exports a file-based router (Next.js, Remix, SvelteKit) serves from the file itself.
var fileRouteExports = map[string]bool{
	"loader": true, "action": true, "GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true, "HEAD": true, "OPTIONS": true,
}

// The handler is a top-level route export, so its file is the route and the file name says what it
// serves. Any other handler (an Express or Nest route in a controller file) has its own route.
func isFileRouteExport(handler *ast.Node) bool {
	handlerParent := tsx.Parent(handler)
	if ast.IsFunctionDeclaration(handler) && ast.IsSourceFile(handlerParent) {
		return astkit.HasExportModifier(handler) && handler.Name() != nil && fileRouteExports[handler.Name().Text()]
	}
	declaration := handlerParent
	if !ast.IsVariableDeclaration(declaration) || tsx.Unreparse(declaration.Initializer()) != handler {
		return false
	}
	statement := tsx.Parent(tsx.Parent(declaration))
	return ast.IsIdentifier(declaration.Name()) &&
		fileRouteExports[declaration.Name().Text()] &&
		ast.IsVariableStatement(statement) &&
		ast.IsSourceFile(tsx.Parent(statement)) &&
		astkit.HasExportModifier(statement)
}

// The handler's name, decorators, route path and, for a file-based route (Remix `invite-accept.tsx`),
// its file name: the words that say what a `token` parameter is for.
func handlerPurposeText(handler *ast.Node) string {
	fileName := ""
	if isFileRouteExport(handler) {
		segments := strings.Split(ast.GetSourceFileOfNode(handler).FileName(), "/")
		fileName = segments[len(segments)-1]
	}
	name := ""
	if ast.IsFunctionLike(handler) && handler.Name() != nil {
		name = nodeText(handler.Name())
	}
	parts := []string{name, fileName}
	if ast.IsMethodDeclaration(handler) && handler.Modifiers() != nil {
		for _, modifier := range handler.Modifiers().Nodes {
			parts = append(parts, nodeText(modifier))
		}
	}
	if handlerParent := tsx.Parent(handler); ast.IsCallExpression(handlerParent) {
		if route := astkit.Argument(handlerParent, 0); route != nil && ast.IsStringLiteralLike(route) {
			parts = append(parts, route.Text())
		}
	}
	return strings.Join(parts, " ")
}

type queryFieldAccess struct {
	name     string
	receiver *ast.Node
}

// queryField returns nil where the TS returns undefined.
func queryField(node *ast.Node) *queryFieldAccess {
	if ast.IsPropertyAccessExpression(node) {
		return &queryFieldAccess{name: node.Name().Text(), receiver: tsx.Unreparse(node.Expression())}
	}
	if ast.IsElementAccessExpression(node) && ast.IsStringLiteralLike(elementArgument(node)) {
		return &queryFieldAccess{name: elementArgument(node).Text(), receiver: tsx.Unreparse(node.Expression())}
	}
	return nil
}

// adonisSource is the TS `'context' | 'request' | undefined`; "" is undefined.
type adonisSource string

const (
	adonisContext adonisSource = "context"
	adonisRequest adonisSource = "request"
)

func adonisRequestSource(expression *ast.Node, parameter *ast.Node, typeChecker *checker.Checker, seen map[*ast.Node]bool) adonisSource {
	value := unwrap(expression)
	if ast.IsPropertyAccessExpression(value) && value.Name().Text() == "request" {
		if adonisRequestSource(value.Expression(), parameter, typeChecker, seen) == adonisContext {
			return adonisRequest
		}
		return ""
	}
	if !ast.IsIdentifier(value) {
		return ""
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(value); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == parameter {
		return adonisContext
	}
	if declaration == nil || seen[declaration] {
		return ""
	}
	seen[declaration] = true
	if ast.IsBindingElement(declaration) {
		return adonisRequestFromBinding(declaration, parameter, typeChecker, seen)
	}
	if ast.IsVariableDeclaration(declaration) && declaration.Parent.Flags&ast.NodeFlagsConst != 0 && declaration.Initializer() != nil {
		return adonisRequestSource(declaration.Initializer(), parameter, typeChecker, seen)
	}
	return ""
}

func adonisRequestFromBinding(declaration *ast.Node, parameter *ast.Node, typeChecker *checker.Checker, seen map[*ast.Node]bool) adonisSource {
	binding := declaration.AsBindingElement()
	if !ast.IsObjectBindingPattern(declaration.Parent) || declaration.Initializer() != nil || binding.DotDotDotToken != nil {
		return ""
	}
	bound := binding.PropertyName
	if bound == nil {
		bound = declaration.Name()
	}
	if name, ok := secexposure.NameText(bound); !ok || name != "request" {
		return ""
	}
	owner := declaration.Parent.Parent
	if owner == parameter {
		return adonisRequest
	}
	if seen[owner] {
		return ""
	}
	seen[owner] = true
	if ast.IsVariableDeclaration(owner) && owner.Parent.Flags&ast.NodeFlagsConst != 0 && owner.Initializer() != nil &&
		adonisRequestSource(owner.Initializer(), parameter, typeChecker, seen) == adonisContext {
		return adonisRequest
	}
	return ""
}

func isAdonisQuery(call *ast.Node, parameter *ast.Node, typeChecker *checker.Checker) bool {
	callee := unwrap(call.Expression())
	return ast.IsPropertyAccessExpression(callee) &&
		callee.Name().Text() == "qs" &&
		adonisRequestSource(callee.Expression(), parameter, typeChecker, map[*ast.Node]bool{}) == adonisRequest
}

func isH3Query(call *ast.Node, handler *ast.Node, parameter *ast.Node) bool {
	path := requestsql.InputPath(call)
	return path != nil &&
		strings.Join(path.Segments, ".") == "getQuery()" &&
		securitybindings.BindingScopeOf(path.Root) == handler &&
		requestsql.IsFrameworkRequestInput(handler, parameter, call)
}

// declaredQueryRequest returns nil where the TS returns undefined.
func declaredQueryRequest(parameter *ast.Node, typeChecker *checker.Checker) *model.TaintField {
	callback := tsx.Parent(parameter)
	if !ast.IsFunctionLike(callback) {
		return nil
	}
	callbackParameters := tsx.Parameters(callback)
	if len(callbackParameters) == 0 || callbackParameters[0] != parameter || !ast.IsIdentifier(parameter.Name()) {
		return nil
	}
	declared := securitybindings.DeclaredTypeImport(parameter.Name(), typeChecker)
	if declared != nil {
		module, exported := declared.Module, ""
		if declared.Exported != nil {
			exported = *declared.Exported
		}
		if module == "next" && exported == "NextApiRequest" {
			return annotatedQueryRequest()
		}
		if (module == "express" || module == "@hapi/hapi") && exported == "Request" {
			return annotatedQueryRequest()
		}
		if module == "fastify" && exported == "FastifyRequest" {
			return annotatedQueryRequest()
		}
		if module == "koa" && (exported == "Context" || exported == "ParameterizedContext") {
			return koaQueryRequest()
		}
		if (module == "@koa/router" || module == "koa-router") && exported == "RouterContext" {
			return koaQueryRequest()
		}
	}
	variable := tsx.Parent(callback)
	if !ast.IsVariableDeclaration(variable) || tsx.Unreparse(variable.Initializer()) != callback || !ast.IsIdentifier(variable.Name()) {
		return nil
	}
	binding := securitybindings.DeclaredTypeImport(variable.Name(), typeChecker)
	if binding != nil && binding.Module == "express" && binding.Exported != nil && *binding.Exported == "RequestHandler" {
		return annotatedQueryRequest()
	}
	return nil
}

// Framework registrations can establish a query-bearing request even without installed typings. It returns nil where
// the TS returns undefined.
func registeredQueryRequest(handler *ast.Node, typeChecker *checker.Checker) *model.TaintField {
	if request.FrameworkHandlerKind(handler) == request.FrameworkHandlerKindKoa || request.IsKoaRegistration(handler) {
		return koaQueryRequest()
	}
	parent := tsx.Parent(handler)
	var option *ast.Node
	if ast.IsMethodDeclaration(handler) {
		option = handler
	} else if ast.IsPropertyAssignment(parent) && tsx.Unreparse(parent.Initializer()) == handler {
		option = parent
	}
	var configuration *ast.Node
	if option != nil {
		configuration = tsx.Parent(option)
	}
	hapiHandler := false
	if configuration != nil && ast.IsObjectLiteralExpression(configuration) && option != nil {
		name, ok := secexposure.NameText(option.Name())
		hapiHandler = ok && name == "handler"
	}
	call := parent
	if hapiHandler {
		call = tsx.Parent(configuration)
	}
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression())) {
		return nil
	}
	callee := tsx.Unreparse(call.Expression())
	receiver := unwrap(callee.Expression())
	factory := receiver
	if ast.IsIdentifier(receiver) {
		factory = sharedmisc.ConstInitializer(receiver, typeChecker)
	}
	if factory == nil || !ast.IsCallExpression(factory) {
		return nil
	}
	// The TS passes `{ checker }` as the context; the Go function reads the program from the checker.
	binding := securitybindings.LibraryCall(factory, &rule.Context{Checker: typeChecker})
	if binding == nil || binding.Module == nil {
		return nil
	}
	if *binding.Module == "@hapi/hapi" &&
		((binding.Method != nil && *binding.Method == "server") || (binding.Exported != nil && *binding.Exported == "server")) &&
		hapiHandler && callee.Name().Text() == "route" && argumentsInclude(call, configuration) {
		return annotatedQueryRequest()
	}
	if *binding.Module == "express" &&
		((binding.Exported != nil && *binding.Exported == "Router") ||
			(binding.Exported != nil && *binding.Exported == "default" && (binding.Method == nil || *binding.Method == "" || *binding.Method == "Router"))) &&
		expressMethods[callee.Name().Text()] && argumentsInclude(call, handler) {
		return annotatedQueryRequest()
	}
	return nil
}

// queryAliasInitializer returns nil where the TS returns undefined.
func queryAliasInitializer(identifier *ast.Node, handler *ast.Node, typeChecker *checker.Checker) *ast.Node {
	immutable := sharedmisc.ConstInitializer(identifier, typeChecker)
	if immutable != nil {
		if ast.GetSourceFileOfNode(immutable) == ast.GetSourceFileOfNode(identifier) {
			return immutable
		}
		return nil
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(identifier); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil ||
		!ast.IsVariableDeclarationList(declaration.Parent) || declaration.Parent.Flags&ast.NodeFlagsLet == 0 ||
		ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(identifier) ||
		declaration.End() > identifier.Pos() || handler.Body() == nil {
		return nil
	}
	for _, reference := range coresyntaxast.ReferencesOf(identifier, handler.Body(), typeChecker) {
		if ast.IsAssignmentTarget(sharedmisc.OutermostExpression(reference)) {
			return nil
		}
	}
	return declaration.Initializer()
}

// queryParameterMember is the request member a parameter holds, nil where it holds none.
func queryParameterMember(declaration *ast.Node, handler *ast.Node, typeChecker *checker.Checker) *model.TaintField {
	if tsx.Parent(declaration) != handler {
		return nil
	}
	if injected, decided := taintpath.NestSource(declaration, typeChecker); decided {
		if injected == nil || injected.Container == nil {
			return nil
		}
		return &model.TaintField{TaintContainer: *injected.Container}
	}
	handlerParameters := tsx.Parameters(handler)
	if len(handlerParameters) == 0 || handlerParameters[0] != declaration {
		return nil
	}
	proven := declaredQueryRequest(declaration, typeChecker)
	if proven == nil {
		proven = registeredQueryRequest(handler, typeChecker)
	}
	if proven != nil {
		return proven
	}
	if declaredType := tsx.DeclaredType(declaration); declaredType != nil &&
		declaredType.Kind != ast.KindAnyKeyword && declaredType.Kind != ast.KindUnknownKeyword {
		return nil
	}
	source, _ := taintpath.ParameterSource(declaration, typeChecker, "")
	if source == nil || source.Container == nil {
		return nil
	}
	return &model.TaintField{TaintContainer: *source.Container}
}

// queryRequestMember returns nil where the TS returns undefined.
func queryRequestMember(expression *ast.Node, handler *ast.Node, typeChecker *checker.Checker, aliasDepth int, allowAliases bool) *model.TaintField {
	value := unwrap(expression)
	if ast.IsIdentifier(value) {
		var declaration *ast.Node
		if symbol := typeChecker.GetSymbolAtLocation(value); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if declaration != nil && ast.IsParameterDeclaration(declaration) {
			return queryParameterMember(declaration, handler, typeChecker)
		}
		var initializer *ast.Node
		if allowAliases && aliasDepth < maxQueryAliasDepth {
			initializer = queryAliasInitializer(value, handler, typeChecker)
		}
		if initializer == nil {
			return nil
		}
		return queryRequestMember(initializer, handler, typeChecker, aliasDepth+1, allowAliases)
	}
	field := queryField(value)
	if field == nil || (field.name != "request" && field.name != "query") {
		return nil
	}
	member := queryRequestMember(field.receiver, handler, typeChecker, aliasDepth, allowAliases)
	if member == nil || member.Fields == nil {
		return nil
	}
	selected, _ := member.Fields.Get(field.name)
	return selected
}

func isQueryObject(expression *ast.Node, handler *ast.Node, typeChecker *checker.Checker, allowAliases bool) bool {
	value := unwrap(expression)
	kind := request.FrameworkHandlerKind(handler)
	if kind != request.FrameworkHandlerKindH3 && kind != request.FrameworkHandlerKindAdonis {
		member := queryRequestMember(value, handler, typeChecker, 0, allowAliases)
		return member != nil && member.Taint == model.TaintKindWhole
	}
	handlerParameters := tsx.Parameters(handler)
	if len(handlerParameters) == 0 || !ast.IsCallExpression(value) {
		return false
	}
	if kind == request.FrameworkHandlerKindH3 {
		return isH3Query(value, handler, handlerParameters[0])
	}
	return isAdonisQuery(value, handlerParameters[0], typeChecker)
}

// True when the handler reads an expiry query value: `@Query('expires')`, `searchParams.get('exp')`,
// `req.query.expires` or `req.query['expiry']`. Other mentions of the word do not count.
func readsExpiryQuery(handler *ast.Node, typeChecker *checker.Checker) bool {
	isExpiryLiteral := func(node *ast.Node) bool {
		return node != nil && ast.IsStringLiteralLike(node) && expiryNames[node.Text()]
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		// A nested function reads its own request, not the handler's, so its expiry reads do not count.
		if node != handler && ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsCallExpression(node) {
			callee := unwrap(node.Expression())
			isQueryDecorator := ast.IsIdentifier(callee) && callee.Text() == "Query"
			isSearchParamsRead := ast.IsPropertyAccessExpression(callee) &&
				searchParamsReaders[callee.Name().Text()] &&
				strings.HasSuffix(nodeText(unwrap(callee.Expression())), "searchParams")
			if (isQueryDecorator || isSearchParamsRead) && isExpiryLiteral(astkit.Argument(node, 0)) {
				return true
			}
		}
		field := queryField(node)
		if field != nil && expiryNames[field.name] && !isWriteOnly(node) &&
			isQueryObject(field.receiver, handler, typeChecker, false) {
			return true
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(handler)
}

func isResponseParameter(expression *ast.Node, handler *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(expression) {
		return false
	}
	var parameter *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(expression); symbol != nil {
		parameter = symbol.ValueDeclaration
	}
	if parameter == nil || !ast.IsParameterDeclaration(parameter) || tsx.Parent(parameter) != handler {
		return false
	}
	declared := securitybindings.DeclaredTypeImport(expression, typeChecker)
	return declared != nil && declared.Module == "express" && declared.Exported != nil && *declared.Exported == "Response"
}

// browserResponse returns 'redirect', 'download', or "" where the TS returns undefined.
func browserResponse(handler *ast.Node, typeChecker *checker.Checker) string {
	if !ast.IsMethodDeclaration(handler) || handler.Body() == nil {
		return ""
	}
	var get *ast.Node
	for _, decorator := range handler.Decorators() {
		expression := tsx.Unreparse(decorator.Expression())
		if ast.IsCallExpression(expression) && ast.IsIdentifier(tsx.Unreparse(expression.Expression())) &&
			tsx.Unreparse(expression.Expression()).Text() == "Get" {
			get = expression
			break
		}
	}
	if get == nil {
		return ""
	}
	route := astkit.Argument(get, 0)
	authorization := route != nil && ast.IsStringLiteralLike(route) && authorizeRoute.Test(route.Text())
	found := ""
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(tsx.Unreparse(node.Expression())) {
			access := tsx.Unreparse(node.Expression())
			name := access.Name().Text()
			browserAction := name == "attachment" || name == "download" || (authorization && name == "redirect")
			if browserAction && isResponseParameter(tsx.Unreparse(access.Expression()), handler, typeChecker) {
				if name == "redirect" {
					found = "redirect"
				} else {
					found = "download"
				}
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	visit(handler.Body())
	return found
}

// incomingReason returns "" where the TS returns undefined.
func incomingReason(handler *ast.Node, credentialName string, typeChecker *checker.Checker) string {
	if normalize(credentialName) != "token" {
		return ""
	}
	if linkTokenHandlerPattern.Test(handlerPurposeText(handler)) || readsExpiryQuery(handler, typeChecker) {
		return linkTokenReason
	}
	return ""
}

// reportIncoming: ownRequest is false for a query that may belong to another URL, which never reaches this server's
// access log. handler is nil where the TS omits it (it then defaults to the enclosing request handler).
func reportIncoming(node *ast.Node, credentialName string, context *model.SecurityRuleContext, handler *ast.Node, ownRequest bool) {
	if handler == nil {
		handler = requestsources.EnclosingRequestHandler(node)
	}
	if !isCredentialName(credentialName) || handler == nil {
		return
	}
	reason := incomingReason(handler, credentialName, context.Checker)
	browserLink := ""
	if reason == "" && normalize(credentialName) == "token" {
		browserLink = browserResponse(handler, context.Checker)
	}
	scoped := browserLink != "" && handler.Body() != nil && ast.IsBlock(handler.Body()) &&
		hasScopedLinkToken(node, handler.Body(), browserLink, context.Checker)
	message := urlSecretsMessage
	if browserLink != "" {
		message = browserLinkMessage
	}
	if scoped {
		reason = scopedLinkReason
	}
	var details *rule.Object
	if reason == "" && ownRequest && !isOnlyTested(node, handler, context.Checker) &&
		!(normalize(credentialName) == "clientsecret" && notSecretValue.Test(nodeText(handler))) {
		details = confirmedDurable(credentialName)
	}
	context.Report(node, urlSecretsRuleId, message, reason, details)
}

// isOnlyTested reports whether the handler only asks if the parameter is there, which is how it refuses one.
func isOnlyTested(node *ast.Node, handler *ast.Node, typeChecker *checker.Checker) bool {
	use := sharedmisc.OutermostExpression(node)
	parent := tsx.Parent(use)
	switch {
	case ast.IsPrefixUnaryExpression(parent), ast.IsTypeOfExpression(parent):
		return true
	case ast.IsIfStatement(parent):
		return true
	case ast.IsConditionalExpression(parent):
		return tsx.Unreparse(parent.AsConditionalExpression().Condition) == use
	case ast.IsBinaryExpression(parent):
		switch parent.AsBinaryExpression().OperatorToken.Kind {
		case ast.KindExclamationEqualsToken, ast.KindExclamationEqualsEqualsToken, ast.KindEqualsEqualsToken, ast.KindEqualsEqualsEqualsToken:
			other := unwrap(parent.AsBinaryExpression().Right)
			return other.Kind == ast.KindNullKeyword || ast.IsIdentifier(other) && other.Text() == "undefined"
		}
	case ast.IsVariableDeclaration(parent) && ast.IsIdentifier(parent.Name()) && handler.Body() != nil:
		references := coresyntaxast.ReferencesOf(parent.Name(), handler.Body(), typeChecker)
		references = slices.DeleteFunc(slices.Clone(references), func(reference *ast.Node) bool { return reference == parent.Name() })
		return len(references) > 0 && !slices.ContainsFunc(references, func(reference *ast.Node) bool {
			return !isOnlyTested(reference, handler, typeChecker)
		})
	}
	return false
}

func isWriteOnly(node *ast.Node) bool {
	target := sharedmisc.OutermostExpression(node)
	parent := tsx.Parent(target)
	return ast.IsDeleteExpression(parent) ||
		(ast.IsBinaryExpression(parent) && tsx.Unreparse(parent.AsBinaryExpression().Left) == target &&
			parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken)
}

func urlSecretsCheckFieldAccess(node *ast.Node, context *model.SecurityRuleContext) {
	field := queryField(node)
	if field == nil || !isCredentialName(field.name) || isWriteOnly(node) {
		return
	}
	for candidate := tsx.Parent(node); candidate != nil; candidate = tsx.Parent(candidate) {
		if !coresyntaxast.HasFunctionBody(candidate) {
			continue
		}
		typeChecker := context.Checker
		handler := candidate
		handlerParameters := tsx.Parameters(handler)
		declaredRequest := len(handlerParameters) > 0 && declaredQueryRequest(handlerParameters[0], typeChecker) != nil
		if !requestsources.IsRequestHandler(candidate) && !declaredRequest && registeredQueryRequest(handler, typeChecker) == nil {
			continue
		}
		if isQueryObject(field.receiver, handler, typeChecker, true) {
			reportIncoming(node, field.name, context, handler, true)
			return
		}
	}
}

// `@Query('password') password: string` on a controller parameter.
func checkQueryDecorator(call *ast.Node, context *model.SecurityRuleContext) {
	callee := unwrap(call.Expression())
	name := astkit.Argument(call, 0)
	if !ast.IsIdentifier(callee) || callee.Text() != "Query" || name == nil || !ast.IsStringLiteralLike(name) {
		return
	}
	decorator := tsx.Parent(call)
	if !ast.IsDecorator(decorator) || !ast.IsParameterDeclaration(tsx.Parent(decorator)) {
		return
	}
	reportIncoming(call, name.Text(), context, nil, true)
}

// `url.searchParams.get('token')` inside a request handler.
func checkSearchParamsRead(call *ast.Node, context *model.SecurityRuleContext) {
	callee := unwrap(call.Expression())
	name := astkit.Argument(call, 0)
	if !ast.IsPropertyAccessExpression(callee) || !searchParamsReaders[callee.Name().Text()] {
		return
	}
	if name == nil || !ast.IsStringLiteralLike(name) {
		return
	}
	receiver := unwrap(callee.Expression())
	var receiverName string
	if ast.IsPropertyAccessExpression(receiver) {
		receiverName = receiver.Name().Text()
	} else {
		receiverName = nodeText(receiver)
	}
	if receiverName != "searchParams" || !isCredentialName(name.Text()) {
		return
	}
	handler := requestsources.EnclosingRequestHandler(call)
	if handler == nil {
		return
	}
	reportIncoming(call, name.Text(), context, handler, isOwnRequestSearchParams(receiver, handler, context.Checker, 0))
}

// isOwnRequestSearchParams reports whether expression is the query of the handler's request: `request.nextUrl.searchParams`,
// `new URL(request.url).searchParams`, or a const holding either.
func isOwnRequestSearchParams(expression *ast.Node, handler *ast.Node, typeChecker *checker.Checker, depth int) bool {
	value := unwrap(expression)
	if depth > maxQueryAliasDepth {
		return false
	}
	if ast.IsIdentifier(value) {
		symbol := typeChecker.GetSymbolAtLocation(value)
		if symbol == nil || symbol.ValueDeclaration == nil {
			return false
		}
		declaration := symbol.ValueDeclaration
		if ast.IsVariableDeclaration(declaration) && declaration.Initializer() != nil {
			return isOwnRequestSearchParams(declaration.Initializer(), handler, typeChecker, depth+1)
		}
		// `const { searchParams } = new URL(request.url)`.
		if ast.IsBindingElement(declaration) && ast.IsVariableDeclaration(declaration.Parent.Parent) && declaration.Parent.Parent.Initializer() != nil {
			return isOwnRequestURL(declaration.Parent.Parent.Initializer(), handler, typeChecker, depth+1)
		}
		return false
	}
	return ast.IsPropertyAccessExpression(value) && value.Name().Text() == "searchParams" &&
		isOwnRequestURL(value.Expression(), handler, typeChecker, depth+1)
}

func isOwnRequestURL(expression *ast.Node, handler *ast.Node, typeChecker *checker.Checker, depth int) bool {
	value := unwrap(expression)
	if depth > maxQueryAliasDepth {
		return false
	}
	if ast.IsIdentifier(value) {
		symbol := typeChecker.GetSymbolAtLocation(value)
		if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsVariableDeclaration(symbol.ValueDeclaration) ||
			symbol.ValueDeclaration.Initializer() == nil {
			return false
		}
		return isOwnRequestURL(symbol.ValueDeclaration.Initializer(), handler, typeChecker, depth+1)
	}
	if ast.IsPropertyAccessExpression(value) {
		return value.Name().Text() == "nextUrl" && isHandlerInput(value.Expression(), handler, typeChecker)
	}
	if !ast.IsNewExpression(value) || nodeText(value.Expression()) != "URL" {
		return false
	}
	address := astkit.Argument(value, 0)
	if address == nil {
		return false
	}
	address = unwrap(address)
	return ast.IsPropertyAccessExpression(address) && address.Name().Text() == "url" &&
		isHandlerInput(address.Expression(), handler, typeChecker)
}

// isHandlerInput reports whether expression is a parameter of the handler, whole or destructured.
func isHandlerInput(expression *ast.Node, handler *ast.Node, typeChecker *checker.Checker) bool {
	value := unwrap(expression)
	if !ast.IsIdentifier(value) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(value)
	if symbol == nil {
		return false
	}
	for declaration := symbol.ValueDeclaration; declaration != nil; declaration = tsx.Parent(declaration) {
		if ast.IsParameterDeclaration(declaration) {
			return tsx.Parent(declaration) == handler
		}
		if !ast.IsBindingElement(declaration) && !ast.IsObjectBindingPattern(declaration) {
			return false
		}
	}
	return false
}

func isLiteralValue(expression *ast.Node) bool {
	node := unwrap(expression)
	return ast.IsStringLiteralLike(node) || ast.IsNumericLiteral(node)
}

// The URL as alternating pieces: literal text, then an expression, so `?token=${x}` and `'?token='
// + x` read alike. A text piece has isText set; a value piece has the expression in value.
type urlPiece struct {
	isText bool
	text   string
	value  *ast.Node
}

func urlPieces(expression *ast.Node) []urlPiece {
	node := unwrap(expression)
	if ast.IsTemplateExpression(node) {
		template := node.AsTemplateExpression()
		pieces := []urlPiece{{isText: true, text: template.Head.Text()}}
		for _, span := range template.TemplateSpans.Nodes {
			pieces = append(pieces, urlPiece{value: span.Expression()}, urlPiece{isText: true, text: span.AsTemplateSpan().Literal.Text()})
		}
		return pieces
	}
	if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		binary := node.AsBinaryExpression()
		return append(urlPieces(binary.Left), urlPieces(binary.Right)...)
	}
	if ast.IsStringLiteralLike(node) {
		return []urlPiece{{isText: true, text: node.Text()}}
	}
	return []urlPiece{{value: node}}
}

// sentCredential is a query parameter and the value it carries.
type sentCredential struct {
	name  string
	value *ast.Node
}

// True when a non-literal value follows `?name=` or `&name=` for a credential name in the URL text.
// It returns the credentials found, so a long-lived one can be told from a link token.
func credentialsInUrl(urlExpression *ast.Node) []sentCredential {
	var found []sentCredential
	precedingText := ""
	for _, piece := range urlPieces(urlExpression) {
		if piece.isText {
			precedingText += piece.text
			continue
		}
		if match := queryNamePattern.Exec(precedingText); match != nil {
			name, _ := match.Group(1)
			if name != "" && !isLiteralValue(piece.value) && isCredentialName(name) {
				found = append(found, sentCredential{name, piece.value})
			}
		}
		// The TypeScript adds a space here, which no query name crosses: only the text after this value can match.
		precedingText = ""
	}
	return found
}

func credentialsInParams(optionsExpression *ast.Node, key string, typeChecker *checker.Checker) []sentCredential {
	options := secexposure.ObjectLiteralOf(optionsExpression, typeChecker)
	var params *ast.Node
	if options != nil {
		var paramsValue *ast.Node
		if found := secexposure.LiteralsFindProperty(options, key); found != nil {
			paramsValue = found.Value
		}
		params = secexposure.ObjectLiteralOf(paramsValue, typeChecker)
	}
	if params == nil {
		return nil
	}
	var found []sentCredential
	for _, property := range params.Properties() {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			continue
		}
		name, ok := secexposure.NameText(property.Name())
		if !ok || name == "" || !isCredentialName(name) {
			continue
		}
		effective, unknown := coresyntaxast.EffectiveProperty(params, name, &coresyntaxast.EffectivePropertyOptions{
			Checker: typeChecker,
			ResolveSpread: func(value *ast.Node) *ast.Node {
				return secexposure.ObjectLiteralOf(value, typeChecker)
			},
		}, 0)
		if effective == nil || unknown {
			continue
		}
		if ast.IsShorthandPropertyAssignment(effective) {
			found = append(found, sentCredential{name, effective.Name()})
		} else if ast.IsPropertyAssignment(effective) && !isLiteralValue(effective.Initializer()) {
			found = append(found, sentCredential{name, effective.Initializer()})
		}
	}
	return found
}

// requestFunctionName returns "" where the TS returns undefined.
func requestFunctionName(call *ast.Node) string {
	callee := unwrap(call.Expression())
	var name string
	var ok bool
	if ast.IsIdentifier(callee) {
		name, ok = callee.Text(), true
	} else {
		name, ok = secexposure.MethodName(call)
	}
	if ok && requestFunctions[name] {
		return name
	}
	return ""
}

func usesSearchParams(call *ast.Node, context *model.SecurityRuleContext) bool {
	callee := unwrap(call.Expression())
	receiver := callee
	if ast.IsPropertyAccessExpression(callee) {
		receiver = unwrap(callee.Expression())
	}
	client := ""
	if info := context.LibraryCall(call); info != nil && info.Module != nil {
		client = *info.Module
	} else if ast.IsIdentifier(receiver) {
		client = receiver.Text()
	}
	return client == "got" || client == "ky"
}

var remoteURLPattern = jsre.MustCompile(`^https?:\/\/[^/]`, "i")
var loopbackURLPattern = jsre.MustCompile(`^https?:\/\/(?:localhost|127\.|0\.0\.0\.0|\[::1\]|host\.docker\.internal)`, "i")

// fixedStart is the text the URL is known to start with, "" when a value the code does not fix comes first.
func fixedStart(expression *ast.Node, typeChecker *checker.Checker) string {
	pieces := urlPieces(expression)
	// A template that opens with a value has an empty head.
	if pieces[0].isText && pieces[0].text != "" {
		return pieces[0].text
	}
	base := pieces[0].value
	if base == nil && len(pieces) > 1 {
		base = pieces[1].value
	}
	if base == nil {
		return ""
	}
	baseType := typeChecker.GetTypeAtLocation(base)
	if baseType.Flags()&checker.TypeFlagsStringLiteral == 0 {
		return ""
	}
	start, _ := baseType.AsLiteralType().Value().(string)
	return start
}

// isProvenLeak reports whether the sent credential is one the receiver did not ask to get in the URL. OAuth forbids a
// client secret there (RFC 6749, 2.3.1). Many vendors take an API key or password only in the query, so those count
// only on a path of the page's own server. A request to this machine crosses no network or proxy.
func isProvenLeak(call, target *ast.Node, credential sentCredential, typeChecker *checker.Checker) bool {
	name := normalize(credential.name)
	if !durableCredentialNames[name] || notSecretValue.Test(nodeText(credential.value)) || flagValue.Test(nodeText(credential.value)) {
		return false
	}
	start := fixedStart(target, typeChecker)
	if strings.HasPrefix(start, "/") && !strings.HasPrefix(start, "//") {
		// Any other client may be set up with a vendor's base URL.
		callee := unwrap(call.Expression())
		return ast.IsIdentifier(callee) && callee.Text() == "fetch"
	}
	return name == "clientsecret" && remoteURLPattern.Test(start) && !loopbackURLPattern.Test(start) && !thirdPartyHostPattern.Test(start)
}

// `fetch(`${base}?api_key=${key}`)`, `axios.get(url, { params: { api_key: key } })`.
func checkOutgoingRequest(call *ast.Node, context *model.SecurityRuleContext) {
	name := requestFunctionName(call)
	if name == "" {
		return
	}
	target := astkit.Argument(call, 0)
	if target == nil {
		return
	}
	searchParams := usesSearchParams(call, context)
	optionsIndex := 1
	if !searchParams && bodyMethods[name] {
		optionsIndex = 2
	}
	options := astkit.Argument(call, optionsIndex)
	if options == nil {
		options = target
	}
	paramsCandidate := unwrap(options)
	canHaveParams := ast.IsObjectLiteralExpression(paramsCandidate) || ast.IsIdentifier(paramsCandidate)
	paramsKey := "params"
	if searchParams {
		paramsKey = "searchParams"
	}
	credentials := credentialsInUrl(target)
	if canHaveParams {
		credentials = append(credentials, credentialsInParams(paramsCandidate, paramsKey, context.Checker)...)
	}
	if len(credentials) == 0 {
		return
	}
	reason := ""
	if thirdPartyHostPattern.Test(nodeText(call)) {
		reason = thirdPartyReason
	}
	var details *rule.Object
	for _, credential := range credentials {
		if reason == "" && isProvenLeak(call, target, credential, context.Checker) {
			details = confirmedDurable(credential.name)
			break
		}
	}
	context.Report(call, urlSecretsRuleId, urlSecretsMessage, reason, details)
}

func urlSecretsCheckCall(call *ast.Node, context *model.SecurityRuleContext) {
	checkQueryDecorator(call, context)
	checkSearchParamsRead(call, context)
	checkOutgoingRequest(call, context)
}
