// Recognizes what middleware mounted ahead of a cookie-authenticated route does: package cookie, session and CSRF
// middleware by import, and project middleware by what it reads from the request or what its factory returns.
package coreproject

import (
	"iter"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestforgeryupload"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindingsexpress"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var cookies = []string{"cookie-parser", "express-session", "cookie-session", "@fastify/session", "@fastify/cookie"}

// libraryMethod is `binding?.method ?? binding?.exported`; "" stands for undefined.
func libraryMethod(binding *model.LibraryCall) string {
	if binding == nil {
		return ""
	}
	if binding.Method != nil {
		return *binding.Method
	}
	if binding.Exported != nil {
		return *binding.Exported
	}
	return ""
}

// libraryModule is `binding?.module`: a missing module is "".
func libraryModule(binding *model.LibraryCall) string {
	if binding == nil || binding.Module == nil {
		return ""
	}
	return *binding.Module
}

// OwnValue is ownValue; nil stands for undefined.
func OwnValue(object *ast.Node, key string) *ast.Node {
	property, _ := coresyntaxast.EffectiveProperty(object, key, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property != nil && ast.IsPropertyAssignment(property) {
		return sharedmisc.UnwrapExpression(property.Initializer())
	}
	return nil
}

// sameSiteValue is the lower-cased literal `sameSite` of the session cookie; ok is false for undefined.
func sameSiteValue(options *ast.Node, sessionModule string) (value string, ok bool) {
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return "", false
	}
	// cookie-session and koa-session take the cookie attributes directly in their options.
	cookie := options
	if sessionModule != "cookie-session" && sessionModule != "koa-session" {
		cookie = OwnValue(options, "cookie")
	}
	if cookie == nil || !ast.IsObjectLiteralExpression(cookie) {
		return "", false
	}
	sameSite := OwnValue(cookie, "sameSite")
	if sameSite == nil || !ast.IsStringLiteralLike(sameSite) {
		return "", false
	}
	return jskit.ToLowerCase(sameSite.Text()), true
}

// StrictCookie is strictCookie; options may be nil.
func StrictCookie(options *ast.Node, sessionModule string) bool {
	value, ok := sameSiteValue(options, sessionModule)
	return ok && value == "strict"
}

// Lax cookies are withheld from cross-site requests that change state, so every checked route method is covered.
const LaxReason = "The session cookie sets SameSite=Lax, which stops browsers sending it on cross-site POST, PUT, PATCH and DELETE requests; confirm no same-site origin (such as another subdomain) is untrusted."

// LaxCookie is laxCookie: only a literal string counts, as for `strict`. options may be nil.
func LaxCookie(options *ast.Node, sessionModule string) bool {
	value, ok := sameSiteValue(options, sessionModule)
	return ok && value == "lax"
}

// LaxSessionMiddleware is laxSessionMiddleware: a session middleware that visibly sets SameSite=Lax.
func LaxSessionMiddleware(argument *ast.Node, context *model.SecurityRuleContext) bool {
	value := sharedmisc.UnwrapExpression(argument)
	if !ast.IsCallExpression(value) {
		return false
	}
	binding := context.LibraryCall(value)
	method := libraryMethod(binding)
	module := libraryModule(binding)
	if module == "" || !slices.Contains(cookies, module) || module == "cookie-parser" {
		return false
	}
	return (method == "*" || method == "default") && LaxCookie(astkit.RawArgument(value, 0), module)
}

// csrf-csrf and csrf-sync return their protection middleware inside a destructured result. Nil stands for undefined.
func destructuredProtection(identifier *ast.Node, context *model.SecurityRuleContext) *MiddlewareVerdictValue {
	element := astkit.ValueDeclaration(identifier, context.Checker)
	if element == nil || !ast.IsBindingElement(element) || element.AsBindingElement().DotDotDotToken != nil {
		return nil
	}
	declaration := element.Parent.Parent
	if !ast.IsObjectBindingPattern(element.Parent) ||
		!ast.IsVariableDeclaration(declaration) ||
		declaration.Parent.Flags&ast.NodeFlagsConst == 0 ||
		declaration.Initializer() == nil {
		return nil
	}
	call := sharedmisc.UnwrapExpression(declaration.Initializer())
	if !ast.IsCallExpression(call) {
		return nil
	}
	binding := context.LibraryCall(call)
	method := libraryMethod(binding)
	property := element.PropertyName()
	if property == nil {
		property = element.Name()
	}
	key := ""
	hasKey := false
	if ast.IsIdentifier(property) || ast.IsStringLiteralLike(property) {
		key, hasKey = property.Text(), true
	}
	module := libraryModule(binding)
	if module == "csrf-csrf" && method == "doubleCsrf" {
		return verdictOf(hasKey && key == "doubleCsrfProtection", MiddlewareVerdictCsrf, MiddlewareVerdictPassive)
	}
	if module == "csrf-sync" && method == "csrfSync" {
		return verdictOf(hasKey && key == "csrfSynchronisedProtection", MiddlewareVerdictCsrf, MiddlewareVerdictPassive)
	}
	return nil
}

// verdictOf is the verdict of one of two kinds, chosen by a condition.
func verdictOf(condition bool, whenTrue MiddlewareVerdictKind, whenFalse MiddlewareVerdictKind) *MiddlewareVerdictValue {
	if condition {
		return &MiddlewareVerdictValue{Kind: whenTrue}
	}
	return &MiddlewareVerdictValue{Kind: whenFalse}
}

// ReachableMiddleware is the generator reachableMiddleware: middleware in nested arrays shares the same chain and
// stops at the first terminal handler.
func ReachableMiddleware(argumentsList []*ast.Node) iter.Seq[*ast.Node] {
	return func(yield func(*ast.Node) bool) {
		walkReachableMiddleware(argumentsList, yield)
	}
}

// walkReachableMiddleware reports false when the consumer stopped the iteration.
func walkReachableMiddleware(argumentsList []*ast.Node, yield func(*ast.Node) bool) bool {
	for _, argument := range argumentsList {
		value := sharedmisc.UnwrapExpression(argument)
		if ast.IsArrayLiteralExpression(value) {
			if !walkReachableMiddleware(value.Elements(), yield) {
				return false
			}
		} else if !yield(value) {
			return false
		}
		if EndsChain(value) {
			break
		}
	}
	return true
}

// MiddlewareKinds is middlewareKinds; method "" stands for undefined (the TS tests `!method`).
func MiddlewareKinds(argument *ast.Node, context *model.SecurityRuleContext, method string) []MiddlewareKind {
	var kinds []MiddlewareKind
	for value := range ReachableMiddleware([]*ast.Node{argument}) {
		verdict := middlewareFactory(value, context)
		if verdict != nil && verdict.Kind == MiddlewareVerdictCookie {
			kinds = append(kinds, MiddlewareKindCookie)
		}
		if verdict != nil && verdict.Kind == MiddlewareVerdictStrict {
			kinds = append(kinds, MiddlewareKindStrict)
		}
		if coverage, ok := CsrfVerdict(verdict); ok && (method == "" || CoversMethod(coverage, method)) {
			kinds = append(kinds, MiddlewareKindCsrf)
		}
	}
	return kinds
}

// csurf's default exclusions apply only to read methods. A supplied dynamic list may also exclude writes.
func csurfVerdict(option *ast.Node) MiddlewareVerdictValue {
	if option == nil {
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictCsrf}
	}
	options := sharedmisc.UnwrapExpression(option)
	if !ast.IsObjectLiteralExpression(options) {
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictCustom}
	}
	property, unknown := coresyntaxast.EffectiveProperty(options, "ignoreMethods", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil && !unknown {
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictCsrf}
	}
	if unknown || !ast.IsPropertyAssignment(property) {
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictCustom}
	}
	ignored := sharedmisc.UnwrapExpression(property.Initializer())
	if !ast.IsArrayLiteralExpression(ignored) {
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictCustom}
	}
	excluded := []string{}
	for _, method := range ignored.Elements() {
		if !ast.IsStringLiteralLike(method) {
			return MiddlewareVerdictValue{Kind: MiddlewareVerdictCustom}
		}
		excluded = append(excluded, jskit.ToLowerCase(method.Text()))
	}
	return MiddlewareVerdictValue{Kind: MiddlewareVerdictCoverage, ExcludedMethods: excluded}
}

// Recognize middleware factories by import and follow a local immutable middleware alias once. Nil stands for
// undefined.
func middlewareFactory(argument *ast.Node, context *model.SecurityRuleContext) *MiddlewareVerdictValue {
	value := sharedmisc.UnwrapExpression(argument)
	if ast.IsIdentifier(value) {
		if declaration := secmisc.ConstantDeclaration(value, context.Checker); declaration != nil && declaration.Initializer() != nil {
			value = sharedmisc.UnwrapExpression(declaration.Initializer())
		}
	}
	if ast.IsIdentifier(value) {
		return destructuredProtection(value, context)
	}
	if !ast.IsCallExpression(value) {
		return nil
	}
	binding := context.LibraryCall(value)
	method := libraryMethod(binding)
	module := libraryModule(binding)
	if module == "" {
		return nil
	}
	if module == "csurf" && (method == "default" || method == "*") {
		verdict := csurfVerdict(astkit.RawArgument(value, 0))
		return &verdict
	}
	if module == "lusca" && method == "csrf" {
		return &MiddlewareVerdictValue{Kind: MiddlewareVerdictCsrf}
	}
	if !slices.Contains(cookies, module) || !(method == "*" || method == "default") {
		return nil
	}
	if module != "cookie-parser" && StrictCookie(astkit.RawArgument(value, 0), module) {
		return &MiddlewareVerdictValue{Kind: MiddlewareVerdictStrict}
	}
	return &MiddlewareVerdictValue{Kind: MiddlewareVerdictCookie}
}

// MiddlewareKind is `'cookie' | 'csrf' | 'strict'`.
type MiddlewareKind string

const (
	MiddlewareKindCookie MiddlewareKind = "cookie"
	MiddlewareKindCsrf   MiddlewareKind = "csrf"
	MiddlewareKindStrict MiddlewareKind = "strict"
)

// CsrfCoverage is `'csrf' | { excludedMethods: readonly string[] }`. Plain is the string form `'csrf'`; otherwise
// ExcludedMethods holds the object form's list.
type CsrfCoverage struct {
	Plain           bool
	ExcludedMethods []string
}

// MiddlewareVerdictKind names the variant of MiddlewareVerdictValue.
type MiddlewareVerdictKind string

const (
	// MiddlewareVerdictCsrf is the string `'csrf'`.
	MiddlewareVerdictCsrf MiddlewareVerdictKind = "csrf"
	// MiddlewareVerdictCoverage is the object `{ excludedMethods }`.
	MiddlewareVerdictCoverage MiddlewareVerdictKind = "coverage"
	MiddlewareVerdictCookie   MiddlewareVerdictKind = "cookie"
	MiddlewareVerdictStrict   MiddlewareVerdictKind = "strict"
	MiddlewareVerdictCustom   MiddlewareVerdictKind = "custom"
	MiddlewareVerdictPassive  MiddlewareVerdictKind = "passive"
	MiddlewareVerdictUnknown  MiddlewareVerdictKind = "unknown"
)

// MiddlewareVerdictValue is the TS type MiddlewareVerdict (renamed: the function of that name keeps it). What a
// mounted middleware is known to do. `custom` may verify requests, `passive` was read and cannot, and `unknown` is
// package middleware or a shape that is not followed. ExcludedMethods is read only for MiddlewareVerdictCoverage.
type MiddlewareVerdictValue struct {
	Kind            MiddlewareVerdictKind
	ExcludedMethods []string
}

// CsrfVerdict is csrfVerdict, a type guard: the coverage when the verdict is `'csrf'` or an object, ok false
// otherwise. verdict is nil when the TS passes undefined.
func CsrfVerdict(verdict *MiddlewareVerdictValue) (coverage CsrfCoverage, ok bool) {
	if verdict == nil {
		return CsrfCoverage{}, false
	}
	switch verdict.Kind {
	case MiddlewareVerdictCsrf:
		return CsrfCoverage{Plain: true}, true
	case MiddlewareVerdictCoverage:
		return CsrfCoverage{ExcludedMethods: verdict.ExcludedMethods}, true
	}
	return CsrfCoverage{}, false
}

func isCsrfVerdict(verdict MiddlewareVerdictValue) bool {
	_, ok := CsrfVerdict(&verdict)
	return ok
}

func excludedMethods(verdict CsrfCoverage) []string {
	if verdict.Plain {
		return nil
	}
	return verdict.ExcludedMethods
}

// CoversMethod is coversMethod.
func CoversMethod(verdict CsrfCoverage, method string) bool {
	return !slices.Contains(excludedMethods(verdict), method)
}

func isRouterDeclaration(declaration *ast.Node, context *model.SecurityRuleContext) bool {
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return false
	}
	call := sharedmisc.UnwrapExpression(declaration.Initializer())
	if !ast.IsCallExpression(call) {
		return false
	}
	binding := context.LibraryCall(call)
	method := libraryMethod(binding)
	return libraryModule(binding) == "express" && (method == "default" || method == "*" || method == "Router")
}

// ImportedRouter is importedRouter; nil stands for undefined.
func ImportedRouter(argument *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	if !ast.IsIdentifier(argument) {
		return nil
	}
	symbol := context.Checker.GetSymbolAtLocation(argument)
	binding := firstDeclaration(symbol)
	if symbol == nil || binding == nil || !ast.IsImportClause(binding) || binding.IsTypeOnly() {
		return nil
	}
	specifier := binding.Parent.ModuleSpecifier()
	if !ast.IsStringLiteralLike(specifier) || !strings.HasPrefix(specifier.Text(), ".") {
		return nil
	}
	target := context.Checker.GetAliasedSymbol(symbol).ValueDeclaration
	if target != nil && ast.IsVariableDeclaration(target) && isRouterDeclaration(target, context) {
		return target
	}
	return nil
}

// Bounds aliases and factories followed from a mounted middleware; a deeper chain counts as a possible check.
const maxMiddlewareFollowDepth = 4

var requestInputStores = []string{"headers", "body", "query", "cookies", "signedCookies"}
var originInputName = jsre.MustCompile(`^(?:origin|refer(?:er|rer)|sec-fetch-site|(?:x[-_])?_?[cx]srf(?:[-_]?token)?)$`, "i")

var expressBodyParsers = []string{"json", "raw", "text", "urlencoded"}

func feedsExpressBodyParser(request *ast.Node, context *model.SecurityRuleContext) bool {
	call := tsx.Parent(request)
	if !ast.IsCallExpression(call) || astkit.RawArgument(call, 0) != request {
		return false
	}
	factory := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsCallExpression(factory) {
		return false
	}
	binding := context.LibraryCall(factory)
	return libraryModule(binding) == "express" && slices.Contains(expressBodyParsers, libraryMethod(binding))
}

func originInputRead(request *ast.Node, context *model.SecurityRuleContext) bool {
	access := tsx.Parent(request)
	if !(ast.IsPropertyAccessExpression(access) || ast.IsElementAccessExpression(access)) || tsx.Unreparse(access.Expression()) != request {
		return false
	}
	fieldText := MemberKeyText(access, context.Checker)
	if fieldText == nil || *fieldText == "" {
		return false
	}
	field := *fieldText
	if originInputName.Test(field) {
		return true
	}
	consumer := tsx.Parent(access)
	if (field == "get" || field == "header") && ast.IsCallExpression(consumer) && tsx.Unreparse(consumer.Expression()) == access {
		headerName := ""
		if text := ConstantText(astkit.RawArgument(consumer, 0), context.Checker); text != nil {
			headerName = *text
		}
		return originInputName.Test(headerName)
	}
	return slices.Contains(requestInputStores, field) && originStoreRead(consumer, access, context)
}

func originStoreRead(consumer *ast.Node, store *ast.Node, context *model.SecurityRuleContext) bool {
	if ast.IsVariableDeclaration(consumer) && tsx.Unreparse(consumer.Initializer()) == store && ast.IsObjectBindingPattern(consumer.Name()) {
		return slices.ContainsFunc(consumer.Name().Elements(), func(element *ast.Node) bool {
			key := element.PropertyName()
			if key == nil {
				key = element.Name()
			}
			return element.AsBindingElement().DotDotDotToken == nil &&
				(ast.IsIdentifier(key) || ast.IsStringLiteralLike(key)) &&
				originInputName.Test(key.Text())
		})
	}
	name := ""
	if text := MemberKeyText(consumer, context.Checker); text != nil {
		name = *text
	}
	return originInputName.Test(name)
}

// requestExpression is the request value a node stands for, or `res.req`; nil for undefined.
func requestExpression(node *ast.Node, request *ast.Node, response *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	declaration := astkit.ValueDeclaration(node, context.Checker)
	if declaration == request {
		return node
	}
	if response == nil || declaration != response {
		return nil
	}
	access := tsx.Parent(node)
	if (ast.IsPropertyAccessExpression(access) || ast.IsElementAccessExpression(access)) &&
		tsx.Unreparse(access.Expression()) == node {
		if name := MemberKeyText(access, context.Checker); name != nil && *name == "req" {
			return access
		}
	}
	return nil
}

func deniesRequest(call *ast.Node, response *ast.Node, context *model.SecurityRuleContext) bool {
	if response == nil || !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) {
		return false
	}
	receiver, name := call.Expression().Expression(), call.Expression().Name()
	if name.Text() != "sendStatus" && name.Text() != "status" {
		return false
	}
	code := astkit.RawArgument(call, 0)
	if code == nil || !ast.IsNumericLiteral(code) {
		return false
	}
	return (code.Text() == "401" || code.Text() == "403") &&
		astkit.ValueDeclaration(receiver, context.Checker) == response
}

func escapesCatch(node *ast.Node, body *ast.Node) bool {
	for child := node; child != body; child = tsx.Parent(child) {
		ancestor := tsx.Parent(child)
		if ast.IsTryStatement(ancestor) && child == ancestor.AsTryStatement().TryBlock && ancestor.AsTryStatement().CatchClause != nil {
			return false
		}
	}
	return true
}

func delegatedOriginCheck(call *ast.Node, requestValue *ast.Node, context *model.SecurityRuleContext) bool {
	helper := astkit.ResolvedDeclaration(call, context.Checker)
	if helper == nil ||
		!(ast.IsFunctionDeclaration(helper) || ast.IsFunctionExpression(helper) || ast.IsArrowFunction(helper)) ||
		helper.Body() == nil ||
		!queryloopsguard.IsProjectSource(ast.GetSourceFileOfNode(helper)) {
		return false
	}
	if ast.GetCombinedModifierFlags(helper)&ast.ModifierFlagsAsync != 0 && !ast.IsAwaitExpression(tsx.Parent(call)) {
		return false
	}
	requestIndex := slices.Index(tsx.Arguments(call), requestValue)
	parameters := tsx.Parameters(helper)
	if requestIndex < 0 || requestIndex >= len(parameters) {
		return false
	}
	request := parameters[requestIndex]
	if !ast.IsIdentifier(request.Name()) {
		return false
	}
	return readsOriginAndThrows(helper.Body(), request, request.Name().Text(), context)
}

func readsOriginAndThrows(body *ast.Node, request *ast.Node, name string, context *model.SecurityRuleContext) bool {
	readsOrigin := false
	rejects := false
	coresyntaxast.ForEachExecutedNode(body, func(node *ast.Node) {
		if ast.IsThrowStatement(node) && escapesCatch(node, body) {
			rejects = true
		}
		if ast.IsIdentifier(node) &&
			node.Text() == name &&
			astkit.ValueDeclaration(node, context.Checker) == request &&
			originInputRead(node, context) {
			readsOrigin = true
		}
	})
	return readsOrigin && rejects
}

// Authentication and decoration also read request data. Contextualize a proven cookie scope only when the
// middleware reads verification input or delegates the request to a check that may reject it.
func mayVerifyOrigin(handler *ast.Node, context *model.SecurityRuleContext) bool {
	parameters := tsx.Parameters(handler)
	var request, response *ast.Node
	if len(parameters) > 0 {
		request = parameters[0]
	}
	if len(parameters) > 1 {
		response = parameters[1]
	}
	if handler.Body() == nil || request == nil || !ast.IsIdentifier(request.Name()) {
		return true
	}
	body := handler.Body()
	requestName := request.Name().Text()
	responseName := ""
	hasResponseName := response != nil && ast.IsIdentifier(response.Name())
	if hasResponseName {
		responseName = response.Name().Text()
	}
	readsInput := false
	delegates := false
	rejects := false
	relmisc.WalkNodes(handler.Body(), func(node *ast.Node) bool {
		if deniesRequest(node, response, context) {
			rejects = true
		}
		if !ast.IsIdentifier(node) || (node.Text() != requestName && !(hasResponseName && node.Text() == responseName)) {
			return false
		}
		value := requestExpression(node, request, response, context)
		if value == nil {
			return false
		}
		if originInputRead(value, context) {
			readsInput = true
			return true
		}
		parent := tsx.Parent(value)
		if !ast.IsCallExpression(parent) || !slices.Contains(tsx.Arguments(parent), value) || feedsExpressBodyParser(value, context) {
			return false
		}
		delegates = true
		if escapesCatch(parent, body) && delegatedOriginCheck(parent, value, context) {
			readsInput = true
			return true
		}
		return false
	}, nil)
	return readsInput || (delegates && rejects)
}

// Packages whose middleware parses, logs, compresses or routes requests but never rejects a cross-site one.
var nonVerifyingPackages = []string{
	"express",
	"body-parser",
	"pino-http",
	"morgan",
	"express-winston",
	"compression",
	"helmet",
}

// Every path of a factory has to return CSRF protection to count as one; one that may verify keeps it possible.
func returnedVerdict(values []*ast.Node, context *model.SecurityRuleContext, depth int) MiddlewareVerdictValue {
	// A factory with no readable return stays a possible check.
	if len(values) == 0 {
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictCustom}
	}
	verdicts := make([]MiddlewareVerdictValue, len(values))
	for index, value := range values {
		verdict := MiddlewareVerdict(value, context, depth)
		// A returned conditional, `.bind()`, binding element or other package call cannot be read, so it may verify.
		if verdict.Kind == MiddlewareVerdictUnknown {
			verdict = MiddlewareVerdictValue{Kind: MiddlewareVerdictCustom}
		}
		verdicts[index] = verdict
	}
	if !slices.ContainsFunc(verdicts, func(verdict MiddlewareVerdictValue) bool { return !isCsrfVerdict(verdict) }) {
		flattened := []string{}
		for _, verdict := range verdicts {
			coverage, _ := CsrfVerdict(&verdict)
			flattened = append(flattened, excludedMethods(coverage)...)
		}
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictCoverage, ExcludedMethods: flattened}
	}
	if !slices.ContainsFunc(verdicts, func(verdict MiddlewareVerdictValue) bool { return verdict.Kind != MiddlewareVerdictPassive }) {
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictPassive}
	}
	return MiddlewareVerdictValue{Kind: MiddlewareVerdictCustom}
}

// A called factory mounts what it returns, so a logger factory returning `pinoHttp()` is package middleware and one
// returning `csurf()` is CSRF protection. Any other function is the handler itself.
func functionVerdict(function *ast.Node, called bool, context *model.SecurityRuleContext, depth int) MiddlewareVerdictValue {
	if called {
		return returnedVerdict(requestforgeryupload.ReturnedValues(function), context, depth+1)
	}
	if mayVerifyOrigin(function, context) {
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictCustom}
	}
	return MiddlewareVerdictValue{Kind: MiddlewareVerdictPassive}
}

// packageModule is the module of a package middleware; "" for undefined.
func packageModule(value *ast.Node, context *model.SecurityRuleContext) string {
	if ast.IsCallExpression(value) {
		return libraryModule(context.LibraryCall(value))
	}
	if binding := securitybindings.ImportedFrom(value, context.Checker); binding != nil {
		return binding.Module
	}
	return ""
}

// MiddlewareVerdict is middlewareVerdict; depth is 0 for the TS default.
//
// A non-inline middleware declared in the project, such as `app.use(requireSameOrigin)` or
// `app.use(sameOrigin())`, that may read where a request came from, so it may be a hand-written CSRF defence.
// Package middleware (`express.json()`, `rateLimit()`) and routers created by Express are not.
func MiddlewareVerdict(argument *ast.Node, context *model.SecurityRuleContext, depth int) MiddlewareVerdictValue {
	if depth > maxMiddlewareFollowDepth {
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictCustom}
	}
	value := sharedmisc.UnwrapExpression(argument)
	if recognized := middlewareFactory(value, context); recognized != nil {
		return *recognized
	}
	// Use the guarded callback when the wrapper demonstrably forwards the request to it.
	if ast.IsCallExpression(value) && len(tsx.Arguments(value)) == 1 {
		if callback := ForwardedHandler(value, context.Checker); callback != nil {
			return functionVerdict(callback, false, context, depth)
		}
	}
	if ast.IsArrayLiteralExpression(value) {
		return middlewareListVerdict(value, context, depth)
	}
	if ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) {
		return functionVerdict(value, false, context, depth)
	}
	if module := packageModule(value, context); module != "" && slices.Contains(nonVerifyingPackages, module) {
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictPassive}
	}
	called := ast.IsCallExpression(value)
	referenceTarget := value
	if called {
		referenceTarget = value.Expression()
	}
	reference := sharedmisc.UnwrapExpression(referenceTarget)
	if !ast.IsIdentifier(reference) {
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictUnknown}
	}
	return referenceVerdict(reference, called, context, depth)
}

// middlewareListVerdict combines the verdicts of an array of middleware: the coverage of its CSRF checks, else the
// most uncertain kind among them.
func middlewareListVerdict(list *ast.Node, context *model.SecurityRuleContext, depth int) MiddlewareVerdictValue {
	var verdicts []MiddlewareVerdictValue
	for element := range ReachableMiddleware(list.Elements()) {
		verdicts = append(verdicts, MiddlewareVerdict(element, context, depth))
	}
	var protections []CsrfCoverage
	for _, verdict := range verdicts {
		if coverage, ok := CsrfVerdict(&verdict); ok {
			protections = append(protections, coverage)
		}
	}
	if len(protections) > 0 {
		shared := []string{}
		for _, method := range excludedMethods(protections[0]) {
			if !slices.ContainsFunc(protections, func(coverage CsrfCoverage) bool { return CoversMethod(coverage, method) }) {
				shared = append(shared, method)
			}
		}
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictCoverage, ExcludedMethods: shared}
	}
	for _, kind := range []MiddlewareVerdictKind{MiddlewareVerdictCustom, MiddlewareVerdictUnknown} {
		if slices.ContainsFunc(verdicts, func(verdict MiddlewareVerdictValue) bool { return verdict.Kind == kind }) {
			return MiddlewareVerdictValue{Kind: kind}
		}
	}
	return MiddlewareVerdictValue{Kind: MiddlewareVerdictPassive}
}

// Resolves a mounted middleware name, or the factory it calls, to its project declaration.
func referenceVerdict(reference *ast.Node, called bool, context *model.SecurityRuleContext, depth int) MiddlewareVerdictValue {
	if depth > maxMiddlewareFollowDepth {
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictCustom}
	}
	if ImportedRouter(reference, context) != nil {
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictPassive}
	}
	symbol := context.Checker.GetSymbolAtLocation(reference)
	if symbol == nil {
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictUnknown}
	}
	imported := slices.ContainsFunc(symbol.Declarations, func(declaration *ast.Node) bool {
		return ast.IsImportClause(declaration) || ast.IsImportSpecifier(declaration)
	})
	target := symbol
	if imported {
		target = context.Checker.GetAliasedSymbol(symbol)
	}
	declaration := firstDeclaration(target)
	if declaration == nil || !queryloopsguard.IsProjectSource(ast.GetSourceFileOfNode(declaration)) {
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictUnknown}
	}
	if ast.IsVariableDeclaration(declaration) {
		return variableReferenceVerdict(reference, declaration, called, context, depth)
	}
	if !ast.IsFunctionDeclaration(declaration) {
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictUnknown}
	}
	// A factory that returns a router mounts routes, which `mountedFactories` follows instead.
	router := securitybindingsexpress.ReturnedRouter(declaration, context.Checker)
	if router != nil && isRouterDeclaration(router, context) {
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictPassive}
	}
	return functionVerdict(declaration, called, context, depth)
}

func variableReferenceVerdict(reference *ast.Node, declaration *ast.Node, called bool, context *model.SecurityRuleContext, depth int) MiddlewareVerdictValue {
	if declaration.Initializer() == nil {
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictUnknown}
	}
	initializer := sharedmisc.UnwrapExpression(declaration.Initializer())
	verdict := variableMiddlewareVerdict(initializer, called, context, depth)
	if declaration.Parent.Flags&ast.NodeFlagsConst != 0 {
		if isCsrfVerdict(verdict) &&
			ast.IsArrayLiteralExpression(initializer) &&
			!exclusiveReturnedArray(reference, declaration, context) {
			return MiddlewareVerdictValue{Kind: MiddlewareVerdictCustom}
		}
		return verdict
	}
	// A mutable initializer is evidence of possible protection only when its value could verify requests.
	if isCsrfVerdict(verdict) || verdict.Kind == MiddlewareVerdictCustom {
		return MiddlewareVerdictValue{Kind: MiddlewareVerdictCustom}
	}
	return MiddlewareVerdictValue{Kind: MiddlewareVerdictUnknown}
}

// `const` fixes the binding. Only a locally created array with no other use keeps its original entries.
func exclusiveReturnedArray(reference *ast.Node, declaration *ast.Node, context *model.SecurityRuleContext) bool {
	if !ast.IsReturnStatement(tsx.Parent(reference)) {
		return false
	}
	scope := secmisc.ScopeOf(declaration)
	if ast.IsSourceFile(scope) || secmisc.ScopeOf(reference) != scope {
		return false
	}
	shared := false
	relmisc.WalkNodes(scope, func(node *ast.Node) bool {
		if node == reference || node == declaration.Name() || !ast.IsIdentifier(node) || node.Text() != reference.Text() {
			return false
		}
		if astkit.ValueDeclaration(node, context.Checker) == declaration {
			shared = true
			return true
		}
		return false
	}, nil)
	return !shared
}

func variableMiddlewareVerdict(initializer *ast.Node, called bool, context *model.SecurityRuleContext, depth int) MiddlewareVerdictValue {
	if !called {
		return MiddlewareVerdict(initializer, context, depth+1)
	}
	if ast.IsArrowFunction(initializer) || ast.IsFunctionExpression(initializer) {
		return functionVerdict(initializer, true, context, depth)
	}
	if ast.IsIdentifier(initializer) {
		return referenceVerdict(initializer, true, context, depth+1)
	}
	// A factory built at runtime, such as `const makeGuard = buildFactory();`, cannot be read.
	return MiddlewareVerdictValue{Kind: MiddlewareVerdictCustom}
}

// An inline handler without a `next` parameter cannot pass control to later middleware.
// A rest parameter may forward `next`, so it is not treated as terminating.
func cannotContinueChain(argument *ast.Node) bool {
	handler := sharedmisc.UnwrapExpression(argument)
	if !(ast.IsArrowFunction(handler) || ast.IsFunctionExpression(handler)) {
		return false
	}
	parameters := tsx.Parameters(handler)
	return len(parameters) < 3 && !slices.ContainsFunc(parameters, func(parameter *ast.Node) bool {
		return parameter.AsParameterDeclaration().DotDotDotToken != nil
	})
}

// EndsChain is endsChain: an array argument ends the chain when any of its handlers cannot pass control onward.
func EndsChain(argument *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(argument)
	if ast.IsArrayLiteralExpression(value) {
		return slices.ContainsFunc(value.Elements(), EndsChain)
	}
	return cannotContinueChain(value)
}
