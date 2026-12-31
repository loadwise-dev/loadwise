package queryloopsrequest

// Stripe's REST API called without the SDK: a global fetch or default
// axios POST to an endpoint that moves money, without an Idempotency-Key.
import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestframework"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The endpoints behind the SDK calls, including reversing a transfer.
var stripeAuthority = jsre.MustCompile(`^https:\/\/api\.stripe\.com(?=\/)`, "i")
var stripeMoneyEndpoint = jsre.MustCompile(`^\/v1\/(payment_intents|charges|refunds|transfers|payouts|subscriptions|topups|transfers\/[^/?#]+\/reversals)\/?(?:[?#].*)?$`, "")
var transferReversal = jsre.MustCompile(`^transfers\/`, "")

// A template substitution stands for one path segment.
const substitution = "id"

type keyHeaderKind int

const (
	absentHeader keyHeaderKind = iota
	omittedHeader
	unknownHeader
	namedHeader
	constantKeyHeader
)

type keyHeader struct {
	kind keyHeaderKind
	name string
}

func constantValue(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := expression
	visited := make(map[*ast.Node]bool)
	for ast.IsIdentifier(value) || ast.IsPropertyAccessExpression(value) {
		if visited[value] {
			return nil
		}
		visited[value] = true
		symbol := perfanalysis.ResolvedSymbol(value, typeChecker)
		if symbol == nil {
			return value
		}
		declaration := symbol.ValueDeclaration
		if declaration == nil && len(symbol.Declarations) > 0 {
			declaration = symbol.Declarations[0]
		}
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
			return value
		}
		if !coresyntaxast.HasBitFlag(tsx.Parent(declaration).Flags, ast.NodeFlagsConst) {
			return value
		}
		value = ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	}
	return value
}

// The URL a string, template or const spells, with substitutions as "id".
func staticUrl(node *ast.Node, typeChecker *checker.Checker) string {
	if node == nil {
		return ""
	}
	value := ast.SkipOuterExpressions(node, ast.OEKAll)
	if ast.IsIdentifier(value) || ast.IsPropertyAccessExpression(value) {
		value = constantValue(value, typeChecker)
	}
	if value == nil {
		return ""
	}
	if ast.IsStringLiteralLike(value) {
		return value.Text()
	}
	if ast.IsTemplateExpression(value) {
		template := value.AsTemplateExpression()
		var text strings.Builder
		text.WriteString(template.Head.Text())
		for _, span := range template.TemplateSpans.Nodes {
			text.WriteString(substitution)
			text.WriteString(span.AsTemplateSpan().Literal.Text())
		}
		return text.String()
	}
	return ""
}

// The money-moving Stripe endpoint a URL names, as /v1/charges.
func moneyEndpoint(url *ast.Node, typeChecker *checker.Checker) string {
	text := staticUrl(url, typeChecker)
	authority := stripeAuthority.Exec(text)
	if authority == nil {
		return ""
	}
	match := stripeMoneyEndpoint.Exec(text[authority.End():])
	if match == nil {
		return ""
	}
	resource := match.Groups[1]
	if transferReversal.Test(resource) {
		resource = "transfers/{id}/reversals"
	}
	return "/v1/" + resource
}

func staticStringProperty(object *ast.Node, key string) string {
	property, unknown := coresyntaxast.EffectiveProperty(object, key, nil, 0)
	if property == nil || unknown || !ast.IsPropertyAssignment(property) {
		return ""
	}
	value := ast.SkipOuterExpressions(property.Initializer(), ast.OEKAll)
	if ast.IsStringLiteralLike(value) {
		return value.Text()
	}
	return ""
}

func axiosOmitsHeader(node *ast.Node, typeChecker *checker.Checker) bool {
	value := constantValue(ast.SkipOuterExpressions(node, ast.OEKAll), typeChecker)
	return value != nil && (value.Kind == ast.KindNullKeyword || value.Kind == ast.KindFalseKeyword ||
		ast.IsVoidExpression(value) || coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker))
}

func tupleMayCarryKey(tuple *ast.Node) bool {
	entry := ast.SkipOuterExpressions(tuple, ast.OEKAll)
	if !ast.IsArrayLiteralExpression(entry) || len(entry.Elements()) != 2 {
		return true
	}
	name, known := perfanalysis.StringValue(tsx.Unreparse(entry.Elements()[0]))
	return !known || jskit.ToLowerCase(name) == requestframework.IdempotencyKeyHeader
}

// A literal key reuses the first response for every payment.
func isConstantKey(node *ast.Node, typeChecker *checker.Checker) bool {
	value := constantValue(ast.SkipOuterExpressions(node, ast.OEKAll), typeChecker)
	return value != nil && ast.IsStringLiteralLike(value)
}

func objectCarriesIdempotencyKey(values *ast.Node, transport paymentTransport, typeChecker *checker.Checker, checkAxiosBuckets bool) keyHeader {
	for _, property := range slices.Backward(values.Properties()) {
		if ast.IsSpreadAssignment(property) {
			return keyHeader{kind: unknownHeader}
		}
		name, known := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !known {
			return keyHeader{kind: unknownHeader}
		}
		if jskit.ToLowerCase(name) == requestframework.IdempotencyKeyHeader {
			if !ast.IsPropertyAssignment(property) {
				return keyHeader{kind: namedHeader, name: name}
			}
			if transport == axiosTransport && axiosOmitsHeader(property.Initializer(), typeChecker) {
				return keyHeader{kind: omittedHeader}
			}
			if isConstantKey(property.Initializer(), typeChecker) {
				return keyHeader{kind: constantKeyHeader}
			}
			return keyHeader{kind: namedHeader, name: name}
		}
		if checkAxiosBuckets && (name == "common" || name == "post") {
			if !ast.IsPropertyAssignment(property) {
				return keyHeader{kind: unknownHeader}
			}
			if axiosOmitsHeader(property.Initializer(), typeChecker) {
				continue
			}
			bucket := ast.SkipOuterExpressions(property.Initializer(), ast.OEKAll)
			if !ast.IsObjectLiteralExpression(bucket) {
				return keyHeader{kind: unknownHeader}
			}
			nested := objectCarriesIdempotencyKey(bucket, transport, typeChecker, false)
			if nested.kind != absentHeader && nested.kind != omittedHeader {
				return nested
			}
		}
	}
	return keyHeader{}
}

// Axios skips certain explicit values when serializing headers, while Fetch
// accepts a tuple array. Absent allows Axios defaults, omitted overrides the
// default. A named header preserves its spelling for value analysis.
func idempotencyHeader(post *stripePostDetails, typeChecker *checker.Checker) keyHeader {
	if post.options == nil {
		return keyHeader{}
	}
	config := ast.SkipOuterExpressions(post.options, ast.OEKAll)
	if !ast.IsObjectLiteralExpression(config) {
		return keyHeader{kind: unknownHeader}
	}
	headers, unknown := coresyntaxast.EffectiveProperty(config, "headers", nil, 0)
	if unknown {
		return keyHeader{kind: unknownHeader}
	}
	if headers == nil {
		return keyHeader{}
	}
	var values *ast.Node
	switch {
	case ast.IsPropertyAssignment(headers):
		values = ast.SkipOuterExpressions(headers.Initializer(), ast.OEKAll)
	case post.transport == fetchTransport && ast.IsShorthandPropertyAssignment(headers):
		values = headers.Name()
	default:
		return keyHeader{kind: unknownHeader}
	}
	if post.transport == fetchTransport {
		resolved := values
		if ast.IsIdentifier(values) && typeChecker != nil {
			if initializer := sharedmisc.ConstInitializer(values, typeChecker); initializer != nil {
				resolved = initializer
			}
		}
		if ast.IsVoidExpression(resolved) || coresyntaxast.IsUnshadowedGlobal(resolved, "undefined", typeChecker) {
			return keyHeader{}
		}
		if ast.IsArrayLiteralExpression(resolved) {
			// A const array can gain a header through another reference before fetch runs.
			if resolved != values && sharedmisc.SingleUseConstValue(values, typeChecker, nil) == nil {
				return keyHeader{kind: unknownHeader}
			}
			if slices.ContainsFunc(resolved.Elements(), tupleMayCarryKey) {
				return keyHeader{kind: unknownHeader}
			}
			return keyHeader{}
		}
	}
	if !ast.IsObjectLiteralExpression(values) {
		return keyHeader{kind: unknownHeader}
	}
	return objectCarriesIdempotencyKey(values, post.transport, typeChecker, post.transport == axiosTransport)
}

type paymentTransport string

const (
	fetchTransport paymentTransport = "fetch"
	axiosTransport paymentTransport = "axios"
)

// The endpoint and options of a POST to a money-moving Stripe endpoint.
type stripePostDetails struct {
	endpoint  string
	transport paymentTransport
	options   *ast.Node
}

// fetch(url, { method: 'POST', headers }).
func fetchPost(call *ast.Node, typeChecker *checker.Checker) *stripePostDetails {
	arguments := tsx.Arguments(call)
	if len(arguments) < 2 {
		return nil
	}
	options := ast.SkipOuterExpressions(arguments[1], ast.OEKAll)
	if !ast.IsObjectLiteralExpression(options) || jskit.ToUpperCase(staticStringProperty(options, "method")) != "POST" {
		return nil
	}
	endpoint := moneyEndpoint(arguments[0], typeChecker)
	if endpoint == "" {
		return nil
	}
	return &stripePostDetails{endpoint: endpoint, transport: fetchTransport, options: options}
}

// axios(config) and axios.request(config) with { method: 'post', url, headers }.
func axiosConfigPost(call *ast.Node, typeChecker *checker.Checker) *stripePostDetails {
	arguments := tsx.Arguments(call)
	if len(arguments) != 1 {
		return nil
	}
	config := ast.SkipOuterExpressions(arguments[0], ast.OEKAll)
	if !ast.IsObjectLiteralExpression(config) || jskit.ToUpperCase(staticStringProperty(config, "method")) != "POST" {
		return nil
	}
	url, unknown := coresyntaxast.EffectiveProperty(config, "url", nil, 0)
	if url == nil || unknown || !ast.IsPropertyAssignment(url) {
		return nil
	}
	endpoint := moneyEndpoint(url.Initializer(), typeChecker)
	if endpoint == "" {
		return nil
	}
	return &stripePostDetails{endpoint: endpoint, transport: axiosTransport, options: config}
}

// axios.post(url, data, config), axios.request(config).
func axiosMethodPost(call *ast.Node, method string, typeChecker *checker.Checker) *stripePostDetails {
	if method == "request" {
		return axiosConfigPost(call, typeChecker)
	}
	arguments := tsx.Arguments(call)
	if method != "post" || len(arguments) == 0 {
		return nil
	}
	endpoint := moneyEndpoint(arguments[0], typeChecker)
	if endpoint == "" {
		return nil
	}
	var options *ast.Node
	if len(arguments) > 2 {
		options = tsx.Unreparse(arguments[2])
	}
	return &stripePostDetails{endpoint: endpoint, transport: axiosTransport, options: options}
}

// Check the call shape before resolving the more expensive receiver type.
func stripePost(call *ast.Node, context *rule.Context) *stripePostDetails {
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if ast.IsIdentifier(callee) && callee.Text() == "fetch" {
		if post := fetchPost(call, context.Checker); post != nil && IsGlobalFetch(callee, context) {
			return post
		}
		return nil
	}
	if ast.IsIdentifier(callee) {
		if post := axiosConfigPost(call, context.Checker); post != nil && requestsql.IsDefaultAxios(callee, context) {
			return post
		}
		return nil
	}
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	receiver := ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll)
	if callee.Name().Text() == "fetch" && coresyntaxast.IsUnshadowedGlobal(receiver, "globalThis", context.Checker) {
		return fetchPost(call, context.Checker)
	}
	if ast.IsIdentifier(receiver) {
		if post := axiosMethodPost(call, callee.Name().Text(), context.Checker); post != nil && requestsql.IsDefaultAxios(receiver, context) {
			return post
		}
	}
	return nil
}

func explicitHeaderValue(options *ast.Node, name string) *ast.Node {
	if options == nil {
		return nil
	}
	config := ast.SkipOuterExpressions(options, ast.OEKAll)
	if !ast.IsObjectLiteralExpression(config) {
		return nil
	}
	headers, unknown := coresyntaxast.EffectiveProperty(config, "headers", nil, 0)
	if headers == nil || unknown || !ast.IsPropertyAssignment(headers) {
		return nil
	}
	entries := ast.SkipOuterExpressions(headers.Initializer(), ast.OEKAll)
	if !ast.IsObjectLiteralExpression(entries) {
		return nil
	}
	entry, unknown := coresyntaxast.EffectiveProperty(entries, name, nil, 0)
	if entry != nil && !unknown && ast.IsPropertyAssignment(entry) {
		return ast.SkipOuterExpressions(entry.Initializer(), ast.OEKAll)
	}
	return nil
}

func generatesUuid(value *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(value) || len(tsx.Arguments(value)) > 0 {
		return false
	}
	callee := ast.SkipOuterExpressions(value.Expression(), ast.OEKAll)
	if ast.IsPropertyAccessExpression(callee) {
		if callee.Name().Text() != "randomUUID" {
			return false
		}
		receiver := ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll)
		origin := securitybindings.ImportedFrom(receiver, typeChecker)
		return coresyntaxast.IsUnshadowedGlobal(receiver, "crypto", typeChecker) ||
			(origin != nil && origin.Exported != nil && *origin.Exported == "*" && (origin.Module == "node:crypto" || origin.Module == "crypto"))
	}
	origin := securitybindings.ImportedFrom(callee, typeChecker)
	return origin != nil && origin.Exported != nil && *origin.Exported == "randomUUID" && (origin.Module == "node:crypto" || origin.Module == "crypto")
}

func retryCallbackCanRegenerateKey(call, options *ast.Node, headerName string, typeChecker *checker.Checker) bool {
	key := explicitHeaderValue(options, headerName)
	if key == nil {
		return false
	}
	generator := constantValue(key, typeChecker)
	if generator == nil || !generatesUuid(generator, typeChecker) {
		return false
	}
	handler := tsx.FindAncestor(tsx.Parent(call), ast.IsFunctionLike)
	if handler == nil || handler != tsx.FindAncestor(tsx.Parent(generator), ast.IsFunctionLike) {
		return false
	}
	owner := tsx.Parent(handler)
	if !ast.IsCallExpression(owner) {
		return false
	}
	arguments := tsx.Arguments(owner)
	if len(arguments) == 0 || tsx.Unreparse(arguments[0]) != handler || len(arguments) > 2 {
		return false
	}
	if len(arguments) == 2 {
		retryOptions := ast.SkipOuterExpressions(arguments[1], ast.OEKAll)
		if !ast.IsObjectLiteralExpression(retryOptions) || len(retryOptions.Properties()) > 0 {
			return false
		}
	}
	binding := securitybindings.ImportedFrom(tsx.Unreparse(owner.Expression()), typeChecker)
	return binding != nil && binding.Module == "p-retry" && binding.Exported != nil && *binding.Exported == "default"
}

func CheckRawHttpPaymentIdempotency(call *ast.Node, context *rule.Context) {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 || slices.ContainsFunc(arguments, ast.IsSpreadElement) {
		return
	}
	post := stripePost(call, context)
	if post == nil {
		return
	}
	header := idempotencyHeader(post, context.Checker)
	defaulted := post.transport == axiosTransport && header.kind == absentHeader &&
		requestframework.PrecedingAxiosPostDefaultSetsLiteralKey(call, context.Checker)
	if (header.kind != absentHeader && header.kind != omittedHeader) || defaulted {
		if post.transport == axiosTransport && requestframework.PrecedingAxiosInterceptorRemovesKey(call, context.Checker) {
			context.Report(call, paymentRuleID,
				"The preceding Axios request interceptor removes the Idempotency-Key before `POST "+post.endpoint+"`. Retain the key so retries reuse the same operation ID.",
				"Other Axios interceptors or configuration may restore the header. Verify the effective request before changing it.", nil)
		} else if header.kind == constantKeyHeader || defaulted {
			context.Report(call, paymentRuleID,
				"`POST "+post.endpoint+"` sends the same `Idempotency-Key` for every payment, so Stripe replays the first response instead of performing the new operation. The key must be unique per operation; derive it from a stable order or attempt id.", "", nil)
		} else if header.name != "" && retryCallbackCanRegenerateKey(call, post.options, header.name, context.Checker) {
			context.Report(call, paymentRuleID,
				"This Stripe request generates its Idempotency-Key inside the retry callback. Generate the key before the callback so each attempt repeats the same operation ID.",
				"The duplicate-operation risk applies if a previous attempt reached Stripe before the callback ran again.", nil)
		}
		return
	}
	if post.transport == axiosTransport {
		context.Report(call, paymentRuleID,
			"`POST "+post.endpoint+"` to Stripe has no request-level `Idempotency-Key`. A retry can move money twice if the effective request omits the key; use a stable order or attempt id.",
			"Verify the effective header if Axios defaults or request interceptors supply it.", nil)
	} else {
		context.Report(call, paymentRuleID,
			"`POST "+post.endpoint+"` to the Stripe API moves money without an `Idempotency-Key` header, so a retried request after a timeout can charge, refund or pay out twice. Send an `Idempotency-Key` header derived from a stable order or attempt id.", "", nil)
	}
}
