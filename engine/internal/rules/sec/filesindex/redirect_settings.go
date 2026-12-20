// Port of lib/security/redirect-settings.ts.
package filesindex

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreproject"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestforgeryupload"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var methods = map[string]bool{"get": true, "head": true, "options": true, "delete": true, "post": true, "put": true, "patch": true, "request": true}
var axiosBodyMethods = map[string]bool{"post": true, "put": true, "patch": true, "postForm": true, "putForm": true, "patchForm": true}
var navigationParameter = jsre.MustCompile(`^(?:to|link|url|uri|host|hostname|origin|endpoint|(?:next|destination|target|redirect|return|callback|continue|forward).*)$`, "i")

const queryDataReason = "The request has a fixed HTTP destination and only known encoded query fields vary. Confirm the endpoint does not use those fields to select a redirect."
const pathDataReason = "The request has a fixed HTTP destination and only whole path segments and known encoded query fields vary. Confirm the endpoint does not use those values to select a redirect."

var navigationQuery = jsre.MustCompile(`[?&](?:to|link|url|uri|host|origin|next|destination|target|redirect|return|callback|continue|forward)\w*=`, "i")

const fixedHostReason = "The code or its configuration fixes the request host; only path or query values come from input. Confirm the host does not redirect based on those values."
const pathSegmentField = "path segment"

var originPrefix = jsre.MustCompile(`^https?:\/\/[^/?#\\@\s]+`, "i")
var queryPairName = jsre.MustCompile(`^[?&]([A-Za-z_][\w.-]*)=$`, "")

// Fetch options that change neither the destination nor whether redirects are followed.
// `next` is Next.js's caching option.
var destinationNeutralFetchOptions = map[string]bool{
	"headers":     true,
	"body":        true,
	"signal":      true,
	"cache":       true,
	"credentials": true,
	"keepalive":   true,
	"next":        true,
}

const maxFixedValueDepth = 8

// queryField is the `QueryField` interface of redirect-settings.ts.
type queryField struct {
	name  string
	value *ast.Node
}

// option returns nil where the TypeScript returns undefined.
func option(object *ast.Node, name string) *ast.Node {
	property, unknown := coresyntaxast.EffectiveProperty(object, name, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil || unknown {
		return nil
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return property.Name()
	}
	if ast.IsPropertyAssignment(property) {
		return sharedmisc.UnwrapExpression(property.Initializer())
	}
	return nil
}

// Only a literal (possibly behind an immutable scalar binding) proves that redirects are disabled. Returns nil where
// the TypeScript returns undefined.
func scalar(expression *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	value := sharedmisc.UnwrapExpression(expression)
	seen := jskit.NewSet[*ast.Node]()
	for value != nil && ast.IsIdentifier(value) {
		if seen.Has(value) {
			return nil
		}
		seen.Add(value)
		var declaration *ast.Node
		if symbol := sharedmisc.SymbolOf(value, context.Checker); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if declaration == nil ||
			!ast.IsVariableDeclaration(declaration) ||
			!coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
			return nil
		}
		value = sharedmisc.UnwrapExpression(declaration.Initializer())
	}
	return value
}

// A value the code fixes without request input: literals, templates of fixed parts, const chains to them and imported
// constants such as a configured app origin (`${WEBAPP_URL}/callback`).
func isFixedValue(expression *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if depth >= maxFixedValueDepth {
		return false
	}
	if ast.IsStringLiteralLike(value) {
		return true
	}
	if ast.IsTemplateExpression(value) {
		for _, span := range value.AsTemplateExpression().TemplateSpans.Nodes {
			if !isFixedValue(span.Expression(), context, depth+1) {
				return false
			}
		}
		return true
	}
	if !ast.IsIdentifier(value) {
		return false
	}
	if binding := securitybindings.ImportedFrom(value, context.Checker); binding != nil && binding.Module != "" {
		return true
	}
	initializer := sharedmisc.ConstInitializer(value, context.Checker)
	return initializer != nil && isFixedValue(initializer, context, depth+1)
}

// Got skips an undefined override and keeps the earlier configuration's value.
func isKnownUndefined(expression *ast.Node, context *model.SecurityRuleContext) bool {
	value := sharedmisc.UnwrapExpression(expression)
	return ast.IsVoidExpression(value) || coresyntaxast.IsUnshadowedGlobal(value, "undefined", context.Checker)
}

// exportedIs is `binding.exported === name`.
func exportedIs(binding *model.ModuleBinding, name string) bool {
	return binding.Exported != nil && *binding.Exported == name
}

// clientCall returns nil where the TypeScript returns undefined.
func clientCall(call *ast.Node, context *model.SecurityRuleContext) *coreproject.RedirectClient {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if coresyntaxast.IsUnshadowedGlobal(callee, "fetch", context.Checker) {
		return &coreproject.RedirectClient{Client: "fetch", Method: "fetch"}
	}
	// ky and superagent also accept static bracket calls such as `ky['get'](url)`.
	bracket := ast.IsElementAccessExpression(callee)
	receiver := callee
	if ast.IsPropertyAccessExpression(callee) || bracket {
		receiver = tsx.Unreparse(callee.Expression())
	}
	binding := securitybindings.ImportedFrom(receiver, context.Checker)
	if binding == nil || binding.Module == "" {
		return coreproject.AgentRedirectClient(call, context.Checker)
	}
	if binding.Module == "ky" || binding.Module == "superagent" {
		return coreproject.OtherRedirectClient(call, context)
	}
	if bracket {
		return nil
	}
	member := ast.IsPropertyAccessExpression(callee)
	namespace := exportedIs(binding, "*") ||
		exportedIs(binding, "default") ||
		(binding.Module == "got" && exportedIs(binding, "got"))
	if member && !namespace {
		return nil
	}
	method := ""
	if member {
		method = callee.Name().Text()
	} else if binding.Exported != nil {
		method = *binding.Exported
	}
	if method == "" {
		return nil
	}
	if (binding.Module == "undici" && method == "fetch") || (binding.Module == "node-fetch" && method == "default") {
		return &coreproject.RedirectClient{Client: "fetch", Method: "fetch"}
	}
	if binding.Module != "axios" && binding.Module != "got" {
		return nil
	}
	if method != "default" &&
		method != "*" &&
		!(binding.Module == "got" && method == "got") &&
		!methods[method] &&
		!(binding.Module == "axios" && axiosBodyMethods[method]) {
		return nil
	}
	return &coreproject.RedirectClient{Client: binding.Module, Method: method}
}

// An options object written inline or held in a `const` object literal. A named object only counts
// when every other use passes it straight to an HTTP client, so no write or helper can change it.
func configObject(expression *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	value := sharedmisc.UnwrapExpression(expression)
	if value == nil || ast.IsObjectLiteralExpression(value) {
		return value
	}
	if !ast.IsIdentifier(value) {
		return value
	}
	initializer := sharedmisc.ConstInitializer(value, context.Checker)
	if initializer == nil || !ast.IsObjectLiteralExpression(initializer) {
		return value
	}
	declaration := tsx.FindAncestor(initializer, ast.IsVariableDeclaration)
	if declaration == nil || !ast.IsIdentifier(declaration.Name()) {
		return value
	}
	passedToClient := func(reference *ast.Node) bool {
		call := tsx.Parent(reference)
		return ast.IsCallExpression(call) && slices.Contains(tsx.Arguments(call), reference) && clientCall(call, context) != nil
	}
	uses := coresyntaxast.ReferencesOf(declaration.Name(), ast.GetSourceFileOfNode(value).AsNode(), context.Checker)
	if slices.ContainsFunc(uses, func(reference *ast.Node) bool { return !passedToClient(reference) }) {
		return value
	}
	return initializer
}

// The fields of an object literal passed to URLSearchParams. A spread of `condition && { name: value }`
// or `condition ? { name: value } : {}` adds fields with fixed names too. The second result is false where the
// TypeScript returns undefined.
func plainQueryFields(fields *ast.Node) ([]queryField, bool) {
	result := []queryField{}
	for _, property := range fields.Properties() {
		if ast.IsSpreadAssignment(property) {
			conditional, ok := conditionalFields(property.Expression())
			if !ok {
				return nil, false
			}
			result = append(result, conditional...)
			continue
		}
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			return nil, false
		}
		name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !ok {
			return nil, false
		}
		value := property.Name()
		if ast.IsPropertyAssignment(property) {
			value = property.Initializer()
		}
		result = append(result, queryField{name: name, value: value})
	}
	return result, true
}

func conditionalFields(expression *ast.Node) ([]queryField, bool) {
	value := sharedmisc.UnwrapExpression(expression)
	var branches []*ast.Node
	if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken {
		branches = []*ast.Node{value.AsBinaryExpression().Right}
	} else if ast.IsConditionalExpression(value) {
		conditional := value.AsConditionalExpression()
		branches = []*ast.Node{conditional.WhenTrue, conditional.WhenFalse}
	} else {
		return nil, false
	}
	result := []queryField{}
	for _, branch := range branches {
		object := sharedmisc.UnwrapExpression(branch)
		if !ast.IsObjectLiteralExpression(object) {
			return nil, false
		}
		found, ok := plainQueryFields(object)
		if !ok {
			return nil, false
		}
		result = append(result, found...)
	}
	return result, true
}

// `new URLSearchParams({...})` or its `.toString()`: values are percent-encoded and the names are fixed. The second
// result is false where the TypeScript returns undefined.
func encodedQueryObject(expression *ast.Node, context *model.SecurityRuleContext) ([]queryField, bool) {
	value := sharedmisc.UnwrapExpression(expression)
	checker := context.Checker
	receiver := value
	if ast.IsCallExpression(value) {
		if len(tsx.Arguments(value)) != 0 {
			return nil, false
		}
		method := sharedmisc.UnwrapExpression(tsx.Unreparse(value.Expression()))
		if !ast.IsPropertyAccessExpression(method) || method.Name().Text() != "toString" {
			return nil, false
		}
		receiver = sharedmisc.UnwrapExpression(tsx.Unreparse(method.Expression()))
	}
	constructor := receiver
	if ast.IsIdentifier(receiver) {
		constructor = sharedmisc.ConstInitializer(receiver, checker)
	}
	if constructor == nil || !ast.IsNewExpression(constructor) || len(tsx.Arguments(constructor)) != 1 {
		return nil, false
	}
	if !coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(tsx.Unreparse(constructor.Expression())), "URLSearchParams", checker) {
		return nil, false
	}
	if ast.IsIdentifier(receiver) {
		var declaration *ast.Node
		if symbol := checker.GetSymbolAtLocation(receiver); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		var creation *ast.Node
		if declaration != nil {
			creation = tsx.FindAncestor(declaration, ast.IsVariableStatement)
		}
		use := tsx.FindAncestor(receiver, ast.IsStatement)
		// A fresh builder consumed in the following statement cannot have been mutated by an earlier use.
		if creation == nil ||
			len(creation.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes) != 1 ||
			use == nil ||
			tsx.Parent(creation) != tsx.Parent(use) ||
			creation.End() != use.Pos() ||
			len(coresyntaxast.ReferencesOf(receiver, use, checker)) != 0 {
			return nil, false
		}
	}
	fields := sharedmisc.UnwrapExpression(tsx.Unreparse(tsx.Arguments(constructor)[0]))
	if !ast.IsObjectLiteralExpression(fields) {
		return nil, false
	}
	return plainQueryFields(fields)
}

// A slash before and a slash or query start after make the span a whole path segment that is not the
// path's tail. Only percent-encoding stops the value itself from adding a `?`, `#` or `/`.
func isWholePathSegment(before string, after string) bool {
	return strings.HasSuffix(before, "/") && (strings.HasPrefix(after, "/") || strings.HasPrefix(after, "?"))
}

// The argument of `encodeURIComponent(value)`, the one call that escapes every URL delimiter. Returns nil where the
// TypeScript returns undefined.
func encodedValue(expression *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	encoded := sharedmisc.UnwrapExpression(expression)
	if !ast.IsCallExpression(encoded) || len(tsx.Arguments(encoded)) != 1 {
		return nil
	}
	if !coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(tsx.Unreparse(encoded.Expression())), "encodeURIComponent", context.Checker) {
		return nil
	}
	return tsx.Arguments(encoded)[0]
}

// templateFieldsResult is the `TemplateFields` interface of redirect-settings.ts.
type templateFieldsResult struct {
	fields         []queryField
	hasPathSegment bool
}

// The values of a template with a fixed http(s) origin: whole path segments, then a query made of
// `name=${encodeURIComponent(value)}` pairs or one URLSearchParams object. Returns nil where the TypeScript returns
// undefined.
func templateFields(expression *ast.Node, context *model.SecurityRuleContext) *templateFieldsResult {
	template := scalar(expression, context)
	if template == nil || !ast.IsTemplateExpression(template) {
		return nil
	}
	headText := template.AsTemplateExpression().Head.Text()
	origin := originPrefix.Exec(headText)
	if origin == nil {
		return nil
	}
	fields := []queryField{}
	// The origin match is a prefix of the head, so a byte slice cuts where `slice(origin[0].length)` does.
	text := headText[len(origin.Groups[0]):]
	inQuery := false
	spans := template.AsTemplateExpression().TemplateSpans.Nodes
	for index, span := range spans {
		if strings.Contains(text, "#") {
			return nil
		}
		queryStart := -1
		if !inQuery {
			queryStart = strings.Index(text, "?")
		}
		if queryStart >= 0 {
			inQuery = true
			text = text[queryStart:]
		}
		isLast := index == len(spans)-1
		literalText := span.AsTemplateSpan().Literal.Text()
		encoded := encodedValue(span.Expression(), context)
		if !inQuery {
			if encoded == nil || !isWholePathSegment(text, literalText) {
				return nil
			}
			fields = append(fields, queryField{name: pathSegmentField, value: encoded})
		} else if text == "?" && isLast && literalText == "" {
			object, ok := encodedQueryObject(span.Expression(), context)
			if !ok {
				return nil
			}
			fields = append(fields, object...)
		} else {
			name := ""
			if pair := queryPairName.Exec(text); pair != nil {
				name, _ = pair.Group(1)
			}
			if name == "" || encoded == nil {
				return nil
			}
			fields = append(fields, queryField{name: name, value: encoded})
		}
		text = literalText
	}
	if strings.Contains(text, "#") || (inQuery && text != "") {
		return nil
	}
	return &templateFieldsResult{
		fields:         fields,
		hasPathSegment: slices.ContainsFunc(fields, func(field queryField) bool { return field.name == pathSegmentField }),
	}
}

func redirectPolicyKey(client string) string {
	if client == "axios" {
		return "maxRedirects"
	}
	if client == "got" {
		return "followRedirect"
	}
	return "redirect"
}

// isZeroNumber is `ts.isNumericLiteral(value) && Number(value.text) === 0`.
func isZeroNumber(value *ast.Node) bool {
	if !ast.IsNumericLiteral(value) {
		return false
	}
	number, ok := jskit.ToNumber(value.Text())
	return ok && number == 0
}

func disablesRedirects(client string, value *ast.Node) bool {
	if value == nil {
		return false
	}
	if client == "axios" {
		return isZeroNumber(value)
	}
	if client == "got" {
		return value.Kind == ast.KindFalseKeyword
	}
	return client == "fetch" && ast.IsStringLiteralLike(value) && (value.Text() == "manual" || value.Text() == "error")
}

func hasDestinationNeutralOptions(call *ast.Node, client string) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) < 2 {
		return true
	}
	options := tsx.Unreparse(arguments[1])
	if client != "fetch" || !ast.IsObjectLiteralExpression(options) {
		return false
	}
	for _, property := range options.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return false
		}
		name, _ := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if name == "method" {
			if !ast.IsStringLiteralLike(property.Initializer()) {
				return false
			}
		} else if !destinationNeutralFetchOptions[name] {
			return false
		}
	}
	return true
}

// CheckSsrfRedirectCall is checkSsrfRedirectCall of redirect-settings.ts. The node is a CallExpression.
func CheckSsrfRedirectCall(call *ast.Node, context *model.SecurityRuleContext) {
	target := clientCall(call, context)
	arguments := tsx.Arguments(call)
	if target == nil || len(arguments) == 0 {
		return
	}
	first := configObject(tsx.Unreparse(arguments[0]), context)
	configFirst := first != nil && (target.Client == "axios" || target.Client == "got") && ast.IsObjectLiteralExpression(first)
	url := first
	if configFirst {
		url = option(first, "url")
	}
	if url == nil || ast.IsStringLiteralLike(url) {
		return
	}
	index := 1
	if target.Client == "axios" && axiosBodyMethods[target.Method] {
		index = 2
	}
	var secondArgument *ast.Node
	if target.Client != "superagent" && index < len(arguments) {
		secondArgument = tsx.Unreparse(arguments[index])
	}
	// Got merges the second options object after the first, so it takes precedence.
	configs := []*ast.Node{configObject(secondArgument, context), nil}
	if configFirst {
		configs[1] = first
	}
	setting := func(key string) *ast.Node {
		for _, config := range configs {
			var value *ast.Node
			if config != nil && ast.IsObjectLiteralExpression(config) {
				value = option(config, key)
			}
			if value == nil || isKnownUndefined(value, context) {
				continue
			}
			return scalar(value, context)
		}
		return nil
	}
	var gotBudget *ast.Node
	if target.Client == "got" {
		gotBudget = setting("maxRedirects")
	}
	if disablesRedirects(target.Client, setting(redirectPolicyKey(target.Client))) ||
		(gotBudget != nil && isZeroNumber(gotBudget)) {
		return
	}
	template := templateFields(url, context)
	var fields []queryField
	if template != nil {
		fields = template.fields
	}
	type fieldTrace struct {
		name  string
		trace *model.Trace
	}
	var traces []fieldTrace
	for _, field := range fields {
		traces = append(traces, fieldTrace{name: field.name, trace: context.Taint.Trace(field.value, model.SinkKindURL, nil)})
	}
	var navigation *fieldTrace
	for position := range traces {
		if traces[position].trace != nil && navigationParameter.Test(traces[position].name) {
			navigation = &traces[position]
			break
		}
	}
	unresolvedNavigation := slices.ContainsFunc(fields, func(field queryField) bool {
		return navigationParameter.Test(field.name) && !isFixedValue(field.value, context, 0)
	})
	// Options on clients such as Axios and Got can contribute independent query fields.
	simpleOptions := hasDestinationNeutralOptions(call, target.Client)
	var trace *model.Trace
	if navigation != nil {
		trace = navigation.trace
	}
	if trace == nil {
		trace = context.Taint.Trace(url, model.SinkKindURL, nil)
	}
	if trace == nil {
		for _, candidate := range traces {
			if candidate.trace != nil {
				trace = candidate.trace
				break
			}
		}
	}
	if trace == nil {
		return
	}
	dataReason := ""
	if template != nil && navigation == nil && !unresolvedNavigation && simpleOptions && !configFirst {
		if template.hasPathSegment {
			dataReason = pathDataReason
		} else {
			dataReason = queryDataReason
		}
	}
	// A raw `pathname` can start with `//` and name another host; a navigation field, or a spread of input
	// into the query, can carry a whole URL for the host to redirect to.
	control := context.Taint.UrlControl(url)
	urlText := tsx.Text(ast.GetSourceFileOfNode(url), url)
	followsExplicitly := setting(redirectPolicyKey(target.Client)) != nil
	hostFixed := !followsExplicitly &&
		control != nil && control.Part == "path" &&
		!control.RawPathname &&
		navigation == nil &&
		!unresolvedNavigation &&
		!navigationQuery.Test(urlText) &&
		!strings.Contains(urlText, "...")
	redirectReason := ""
	if requestforgeryupload.UsesGuardedDispatcher(call, context) {
		redirectReason = requestforgeryupload.GuardedDispatcherReason
	} else if dataReason != "" {
		redirectReason = dataReason
	} else if requestforgeryupload.FollowsConfiguredHost(url, context) {
		redirectReason = requestforgeryupload.ConfiguredHostReason
	} else if hostFixed {
		redirectReason = fixedHostReason
	}
	context.Report(
		call,
		"ssrf-redirect-bypass",
		"This request uses a request-derived URL without a visible policy disabling automatic redirects. Check each redirect destination or disable automatic redirects for this client.",
		redirectReason,
		rule.NewObject().Set("taint", trace),
	)
}
