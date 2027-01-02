// ssrf-request-url: an outgoing HTTP request whose host a caller chooses.
package requestforgeryrootcookie

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestforgeryupload"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// urlArgument is a URL-bearing expression of a client call; hostOnly marks an options object's `host` and `hostname`.
// overridable: `baseURL` is ignored by the client when the request URL is absolute.
type urlArgument struct {
	expression  *ast.Node
	hostOnly    bool
	overridable bool
}

const ssrfRuleId = "ssrf-request-url"

func ssrfMessage(label string) string {
	return "The request URL host comes from `" + label + "`, so a caller can make this server reach internal addresses. Parse it with `new URL()` and allow only known hosts, or build the URL from a fixed origin."
}

const hostHeaderReason = "The host comes from the Host header; a reverse proxy that accepts only known hosts makes this unreachable."

// Headers and cookies are still reported, since the caller sets them too, but stay unconfirmed: a
// proxy in front of the app often rewrites them (Host, X-Forwarded-*), which this code cannot show.
// So does the raw request target, which is a path unless the client sends an absolute-form line.
const confirmedConfidence = "confirmed"
const confirmedConfidenceReason = "The request host comes from the request's URL, query, route parameters or body, and nothing checks it against allowed hosts."

// The `request` family also takes the URL as an options object's `uri`.
var requestModules = map[string]bool{"request": true, "request-promise": true, "request-promise-native": true, "postman-request": true}
var fetchModules = map[string]bool{"node-fetch": true, "cross-fetch": true, "isomorphic-fetch": true, "undici": true}
var nodeAgentModules = map[string]bool{"node-fetch": true, "cross-fetch": true, "isomorphic-fetch": true, "needle": true}

// Agents from these packages refuse private and loopback addresses.
var filterModules = map[string]bool{"ssrf-req-filter": true, "request-filtering-agent": true}

type transport string

const (
	transportHttp  transport = "http"
	transportHttps transport = "https"
)

// transportSet is a Set<Transport>; the nil set is the TypeScript `undefined` where a function returns one.
type transportSet map[transport]bool

func allTransports() transportSet {
	return transportSet{transportHttp: true, transportHttps: true}
}

var httpsPrefix = jsre.MustCompile(`^https:\/\/`, "i")
var httpPrefix = jsre.MustCompile(`^http:\/\/`, "i")

// urlOptions is the options object a call passes inline, or through a const initialized with an object literal
// that no code changes or hands elsewhere. A named object with a property write, spread, accessor
// or computed key can take its URL from elsewhere, so the caller keeps it whole.
func urlOptions(argument *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	value := strip(argument)
	if ast.IsObjectLiteralExpression(value) {
		if everyPlainField(value) {
			return value
		}
		return nil
	}
	if !ast.IsIdentifier(value) {
		return nil
	}
	symbol := context.Checker.GetSymbolAtLocation(value)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	initializer := sharedmisc.ConstInitializer(value, context.Checker)
	if symbol == nil || declaration == nil || initializer == nil || !ast.IsObjectLiteralExpression(initializer) {
		return nil
	}
	if taintpath.IsReassigned(secmisc.ScopeOf(declaration), symbol, context.Checker, true, nil) {
		return nil
	}
	named := optionsObject(argument, context)
	if named != nil && everyPlainField(named) {
		return named
	}
	return nil
}

func everyPlainField(options *ast.Node) bool {
	for _, property := range options.Properties() {
		if !isPlainField(property) {
			return false
		}
	}
	return true
}

func isPlainField(property *ast.Node) bool {
	return (ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property)) &&
		!ast.IsComputedPropertyName(property.Name())
}

// optionWrites: whole-object taint does not include property writes through a second name. Follow aliases and
// direct parameter assignments, retaining the caller's expression as the taint source.
func optionWrites(argument *ast.Node, context *model.SecurityRuleContext) []urlArgument {
	value := strip(argument)
	if !ast.IsIdentifier(value) {
		return nil
	}
	declaration := astkit.ValueDeclaration(value, context.Checker)
	if declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		!ast.IsIdentifier(declaration.Name()) ||
		declaration.Initializer() == nil ||
		!ast.IsObjectLiteralExpression(strip(declaration.Initializer())) {
		return nil
	}
	writes := []urlArgument{}
	scope := secmisc.ScopeOf(declaration)
	aliases := []*ast.Node{declaration.Name()}
	known := map[*ast.Node]bool{declaration.Name(): true}
	for index := 0; index < len(aliases); index++ {
		for _, reference := range coresyntaxast.ReferencesOf(aliases[index], scope, context.Checker) {
			if reference.Pos() >= value.Pos() {
				continue
			}
			use := sharedmisc.OutermostExpression(reference)
			parent := tsx.Parent(use)
			if ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == use && ast.IsIdentifier(parent.Name()) &&
				!known[parent.Name()] {
				known[parent.Name()] = true
				aliases = append(aliases, parent.Name())
			}
			if write, ok := assignedOption(use); ok {
				writes = append(writes, write)
			}
			if ast.IsCallExpression(parent) && expressionOf(parent) != use && clientCall(parent, context) == nil {
				writes = append(writes, helperWrites(parent, use, context)...)
			}
		}
	}
	return writes
}

var addressFields = map[string]bool{
	"url": true, "uri": true, "baseURL": true, "prefixUrl": true, "origin": true, "host": true, "hostname": true,
}

func assignedOption(receiver *ast.Node) (urlArgument, bool) {
	access := tsx.Parent(receiver)
	if (!ast.IsPropertyAccessExpression(access) && !ast.IsElementAccessExpression(access)) ||
		expressionOf(access) != receiver {
		return urlArgument{}, false
	}
	name, known := coresyntaxast.StaticMemberName(access)
	assignment := tsx.Parent(access)
	if !known || name == "" || !addressFields[name] ||
		!ast.IsBinaryExpression(assignment) ||
		tsx.Unreparse(assignment.AsBinaryExpression().Left) != access ||
		assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return urlArgument{}, false
	}
	return urlArgument{
		expression: tsx.Unreparse(assignment.AsBinaryExpression().Right),
		hostOnly:   name == "hostname" || name == "host",
	}, true
}

func helperWrites(call *ast.Node, options *ast.Node, context *model.SecurityRuleContext) []urlArgument {
	signature := context.Checker.GetResolvedSignature(call)
	if signature == nil {
		return nil
	}
	declaration := signature.Declaration()
	if declaration == nil || !ast.IsFunctionLike(declaration) {
		return nil
	}
	parameters := tsx.Parameters(declaration)
	var parameter *ast.Node
	if index := indexOfNode(astkit.Arguments(call), options); index >= 0 && index < len(parameters) {
		parameter = parameters[index].Name()
	}
	body := securitybindings.BodyOf(declaration)
	if body == nil || parameter == nil || !ast.IsIdentifier(parameter) {
		return nil
	}
	var writes []urlArgument
	for _, reference := range coresyntaxast.ReferencesOf(parameter, body, context.Checker) {
		write, ok := assignedOption(sharedmisc.OutermostExpression(reference))
		if !ok {
			continue
		}
		source := strip(write.expression)
		if !ast.IsIdentifier(source) {
			writes = append(writes, write)
			continue
		}
		sourceDeclaration := astkit.ValueDeclaration(source, context.Checker)
		index := -1
		for position, entry := range parameters {
			if entry == sourceDeclaration {
				index = position
				break
			}
		}
		replacement := argumentAt(call, index)
		if replacement == nil {
			replacement = source
		}
		write.expression = replacement
		writes = append(writes, write)
	}
	return writes
}

func addressOption(client *clientCallRecord, options *ast.Node, name string, context *model.SecurityRuleContext) *ast.Node {
	var override *ast.Node
	if options != nil {
		override = effectiveOption(options, name, context)
	}
	if override != nil || client.defaults == nil {
		return override
	}
	inherited := urlOptions(client.defaults, context)
	if inherited == nil {
		return nil
	}
	return effectiveOption(inherited, name, context)
}

func isFalseKeyword(node *ast.Node) bool {
	return node != nil && node.Kind == ast.KindFalseKeyword
}

func isNullKeyword(node *ast.Node) bool {
	return node != nil && node.Kind == ast.KindNullKeyword
}

func configuredAddress(call *ast.Node, client *clientCallRecord, firstOptions *ast.Node, context *model.SecurityRuleContext) *urlArgument {
	module, method := client.module, client.method
	axios := module == "axios" || module == "@nestjs/axios"
	nodeHttp := module == "http" || module == "https"
	if !axios && !nodeHttp && module != "got" && module != "ky" {
		return nil
	}
	payload := axios && (method == "post" || method == "put" || method == "patch")
	configIndex := 1
	if payload {
		configIndex = 2
	}
	config := argumentAt(call, configIndex)
	options := firstOptions
	if options == nil && config != nil {
		options = urlOptions(config, context)
	}
	// Node derives hostname from the URL, and hostname takes precedence over host.
	if nodeHttp {
		var hostname *ast.Node
		if firstOptions == nil && options != nil {
			hostname = effectiveOption(options, "hostname", context)
		}
		if hostname != nil {
			return &urlArgument{expression: hostname, hostOnly: true}
		}
		return nil
	}
	name := "prefixUrl"
	if axios {
		name = "baseURL"
	}
	address := addressOption(client, options, name, context)
	if address == nil {
		return nil
	}
	var url *ast.Node
	if firstOptions != nil {
		url = effectiveOption(firstOptions, "url", context)
	} else {
		url = argumentAt(call, 0)
	}
	if axios &&
		url != nil &&
		len(possibleTransports(url, context, 0)) == 1 &&
		!isFalseKeyword(addressOption(client, options, "allowAbsoluteUrls", context)) {
		return nil
	}
	return &urlArgument{expression: address, hostOnly: false, overridable: axios}
}

// urlArguments are the URL-bearing expressions of a client call: [{ expression, hostOnly }].
func urlArguments(call *ast.Node, client *clientCallRecord, context *model.SecurityRuleContext) []urlArgument {
	module, method := client.module, client.method
	style := clients[module]
	if module == "fetch" {
		style = clientStyleURL
	}
	if fetchModules[module] && method != "" && method != "fetch" && method != "request" && method != "stream" {
		return nil
	}
	if style != clientStyleOptions && method != "" && !verbMethods[method] {
		return nil
	}
	if style == clientStyleOptions && (method == "" || (method != "get" && method != "request")) {
		return nil
	}
	methodFirst := style == clientStyleMethodURL && (method == "" || method == "request")
	firstIndex := 0
	if methodFirst {
		firstIndex = 1
	}
	first := argumentAt(call, firstIndex)
	if first == nil {
		return nil
	}
	options := urlOptions(first, context)
	configured := configuredAddress(call, client, options, context)
	found := []urlArgument{}
	if configured != nil {
		found = append(found, *configured)
	}
	if options == nil {
		result := []urlArgument{{expression: first, hostOnly: false}}
		result = append(result, optionWrites(first, context)...)
		return append(result, found...)
	}
	urlNames := []string{"url", "origin"}
	if requestModules[module] {
		urlNames = []string{"url", "uri"}
	}
	for _, name := range urlNames {
		if value := effectiveOption(options, name, context); value != nil {
			found = append(found, urlArgument{expression: value, hostOnly: false})
		}
	}
	for _, name := range []string{"hostname", "host"} {
		if value := effectiveOption(options, name, context); value != nil {
			found = append(found, urlArgument{expression: value, hostOnly: true})
		}
	}
	return found
}

func optionsObject(expression *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	current := sharedmisc.UnwrapExpression(expression)
	for depth := 0; depth < 4 && ast.IsIdentifier(current); depth++ {
		declaration := astkit.ValueDeclaration(current, context.Checker)
		if declaration != nil && ast.IsVariableDeclaration(declaration) && optionsMutatedOrEscaped(current, declaration, context) {
			return nil
		}
		initializer := sharedmisc.ConstInitializer(current, context.Checker)
		if initializer == nil {
			return nil
		}
		current = initializer
	}
	if ast.IsObjectLiteralExpression(current) {
		return current
	}
	return nil
}

func effectiveOption(options *ast.Node, name string, context *model.SecurityRuleContext) *ast.Node {
	property, _ := coresyntaxast.EffectiveProperty(options, name, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil {
		return nil
	}
	if ast.IsPropertyAssignment(property) {
		return tsx.Unreparse(property.Initializer())
	}
	if ast.IsShorthandPropertyAssignment(property) {
		if initializer := sharedmisc.ConstInitializer(property.Name(), context.Checker); initializer != nil {
			return initializer
		}
		return property.Name()
	}
	return nil
}

// protocolFromPrefix is the transport a URL text starts with; ok is false where the TypeScript returns undefined.
func protocolFromPrefix(text string) (fixed transport, ok bool) {
	if httpsPrefix.Test(text) {
		return transportHttps, true
	}
	if httpPrefix.Test(text) {
		return transportHttp, true
	}
	return "", false
}

func possibleTransports(expression *ast.Node, context *model.SecurityRuleContext, depth int) transportSet {
	if depth >= 4 {
		return allTransports()
	}
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsIdentifier(value) {
		initializer := sharedmisc.ConstInitializer(value, context.Checker)
		if initializer != nil {
			return possibleTransports(initializer, context, depth+1)
		}
		return allTransports()
	}
	if ast.IsStringLiteralLike(value) {
		if fixed, ok := protocolFromPrefix(value.Text()); ok {
			return transportSet{fixed: true}
		}
		return allTransports()
	}
	if ast.IsTemplateExpression(value) {
		if fixed, ok := protocolFromPrefix(value.AsTemplateExpression().Head.Text()); ok {
			return transportSet{fixed: true}
		}
		return allTransports()
	}
	if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		left := possibleTransports(tsx.Unreparse(value.AsBinaryExpression().Left), context, depth+1)
		if len(left) == 1 {
			return left
		}
	}
	if ast.IsNewExpression(value) && (len(astkit.Arguments(value)) == 1 || len(astkit.Arguments(value)) == 2) {
		return possibleTransports(argumentAt(value, 0), context, depth+1)
	}
	return allTransports()
}

func requiredTransports(candidates []urlArgument, client *clientCallRecord, context *model.SecurityRuleContext) transportSet {
	if client.module == "http" {
		return transportSet{transportHttp: true}
	}
	if client.module == "https" {
		return transportSet{transportHttps: true}
	}
	required := transportSet{}
	hasAbsoluteUrl := false
	for _, candidate := range candidates {
		if !candidate.overridable && len(possibleTransports(candidate.expression, context, 0)) == 1 {
			hasAbsoluteUrl = true
			break
		}
	}
	for _, candidate := range candidates {
		if candidate.overridable && hasAbsoluteUrl {
			continue
		}
		for transportName := range possibleTransports(candidate.expression, context, 0) {
			required[transportName] = true
		}
	}
	return required
}

func singleReturnExpression(body *ast.Node) *ast.Node {
	statements := tsx.Statements(body)
	if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) {
		return nil
	}
	return tsx.Unreparse(statements[0].Expression())
}

func filteringFactoryTransports(value *ast.Node, context *model.SecurityRuleContext) transportSet {
	root := sharedmisc.UnwrapExpression(expressionOf(value))
	memberName := ""
	hasMemberName := false
	if ast.IsPropertyAccessExpression(root) {
		memberName = root.Name().Text()
		hasMemberName = true
	}
	for root != nil && (ast.IsCallExpression(root) || ast.IsNewExpression(root) || ast.IsPropertyAccessExpression(root)) {
		root = sharedmisc.UnwrapExpression(expressionOf(root))
	}
	var binding *model.ModuleBinding
	if root != nil && ast.IsIdentifier(root) {
		binding = securitybindings.ImportedFrom(root, context.Checker)
	}
	if binding == nil || !filterModules[binding.Module] {
		return nil
	}
	exported := exportedOf(binding)
	if hasMemberName {
		exported = memberName
	}
	if binding.Module == "request-filtering-agent" {
		if exported == "RequestFilteringHttpAgent" {
			return transportSet{transportHttp: true}
		}
		if exported == "RequestFilteringHttpsAgent" {
			return transportSet{transportHttps: true}
		}
	}
	return allTransports()
}

func filteringSingletonTransports(value *ast.Node, context *model.SecurityRuleContext) transportSet {
	root := sharedmisc.UnwrapExpression(expressionOf(value))
	var binding *model.ModuleBinding
	if ast.IsIdentifier(root) {
		binding = securitybindings.ImportedFrom(root, context.Checker)
	}
	if binding == nil || !filterModules[binding.Module] {
		return nil
	}
	if binding.Module == "request-filtering-agent" {
		if value.Name().Text() == "globalHttpAgent" {
			return transportSet{transportHttp: true}
		}
		if value.Name().Text() == "globalHttpsAgent" {
			return transportSet{transportHttps: true}
		}
	}
	return allTransports()
}

func filteringAgentTransports(expression *ast.Node, context *model.SecurityRuleContext, depth int) transportSet {
	if depth >= 4 {
		return nil
	}
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsIdentifier(value) {
		binding := securitybindings.ImportedFrom(value, context.Checker)
		if binding != nil && filterModules[binding.Module] {
			return allTransports()
		}
		initializer := sharedmisc.ConstInitializer(value, context.Checker)
		if initializer != nil {
			return filteringAgentTransports(initializer, context, depth+1)
		}
		return nil
	}
	if ast.IsArrowFunction(value) && !ast.IsBlock(tsx.Unreparse(value.Body())) {
		return filteringAgentTransports(value.Body(), context, depth+1)
	}
	if ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) {
		var returned *ast.Node
		if body := tsx.Unreparse(value.Body()); ast.IsBlock(body) {
			returned = singleReturnExpression(body)
		}
		if returned == nil {
			return nil
		}
		return filteringAgentTransports(returned, context, depth+1)
	}
	if ast.IsPropertyAccessExpression(value) {
		return filteringSingletonTransports(value, context)
	}
	if ast.IsCallExpression(value) || ast.IsNewExpression(value) {
		return filteringFactoryTransports(value, context)
	}
	return nil
}

// addOptionTransports adds the transports of an agent option; restrictTo "" is the TypeScript `undefined`.
func addOptionTransports(target transportSet, expression *ast.Node, restrictTo transport, context *model.SecurityRuleContext) {
	var transports transportSet
	if expression != nil {
		transports = filteringAgentTransports(expression, context, 0)
	}
	if transports == nil {
		return
	}
	for transportName := range transports {
		if restrictTo == "" || transportName == restrictTo {
			target[transportName] = true
		}
	}
}

func coveredTransports(call *ast.Node, client *clientCallRecord, context *model.SecurityRuleContext) transportSet {
	covered := transportSet{}
	for _, argument := range astkit.Arguments(call) {
		options := optionsObject(argument, context)
		if options == nil {
			continue
		}
		switch {
		case client.module == "axios" || client.module == "@nestjs/axios":
			addOptionTransports(covered, effectiveOption(options, "httpAgent", context), transportHttp, context)
			addOptionTransports(covered, effectiveOption(options, "httpsAgent", context), transportHttps, context)
		case client.module == "http":
			addOptionTransports(covered, effectiveOption(options, "agent", context), transportHttp, context)
		case client.module == "https":
			addOptionTransports(covered, effectiveOption(options, "agent", context), transportHttps, context)
		case client.module == "got":
			agent := effectiveOption(options, "agent", context)
			var agentOptions *ast.Node
			if agent != nil {
				agentOptions = optionsObject(agent, context)
			}
			if agentOptions != nil {
				addOptionTransports(covered, effectiveOption(agentOptions, "http", context), transportHttp, context)
				addOptionTransports(covered, effectiveOption(agentOptions, "https", context), transportHttps, context)
			}
		case requestModules[client.module]:
			// Redirects and environment proxies can switch to a different transport.
			if !isFalseKeyword(effectiveOption(options, "followRedirect", context)) ||
				!isNullKeyword(effectiveOption(options, "proxy", context)) {
				continue
			}
			addOptionTransports(covered, effectiveOption(options, "agent", context), "", context)
		case nodeAgentModules[client.module]:
			addOptionTransports(covered, effectiveOption(options, "agent", context), "", context)
		}
	}
	return covered
}

func hasFilteringAgent(call *ast.Node, candidates []urlArgument, client *clientCallRecord, context *model.SecurityRuleContext) bool {
	required := requiredTransports(candidates, client, context)
	if len(required) == 0 {
		return false
	}
	// Redirect-following clients may switch transport after the initial URL.
	if client.module == "axios" || client.module == "@nestjs/axios" || client.module == "got" {
		last := lastOf(astkit.Arguments(call))
		var options *ast.Node
		if last != nil {
			options = optionsObject(last, context)
		}
		var limit *ast.Node
		if options != nil {
			limit = effectiveOption(options, "maxRedirects", context)
		}
		disabled := false
		if limit != nil && limit.Kind == ast.KindNumericLiteral {
			if number, ok := jskit.ToNumber(limit.Text()); ok && number == 0 {
				disabled = true
			}
		}
		if !disabled && client.module == "got" && options != nil &&
			isFalseKeyword(effectiveOption(options, "followRedirect", context)) {
			disabled = true
		}
		if !disabled {
			required[transportHttp] = true
			required[transportHttps] = true
		}
	}
	covered := coveredTransports(call, client, context)
	for transportName := range required {
		if !covered[transportName] {
			return false
		}
	}
	return true
}

// isDestinationConstrained: a host or origin the code fixes or checks before the call, so the input cannot pick the
// destination.
func isDestinationConstrained(call *ast.Node, expression *ast.Node, hostOnly bool, context *model.SecurityRuleContext) bool {
	if queryloopsguard.IsAllowedHost(call, expression, context, hostOnly, nil) {
		return true
	}
	if hostOnly {
		return false
	}
	return queryloopsguard.IsAllowedOriginPrefix(call, expression, context.Checker) ||
		requestforgeryupload.IsParsedHostAllowlisted(call, optionsUrl(expression, context), context.Checker) ||
		hasFixedRewrittenOrigin(call, optionsUrl(expression, context), context)
}

func contextualReason(call *ast.Node, expression *ast.Node, hostOnly bool, control *model.UrlControl, context *model.SecurityRuleContext) string {
	trace := &control.Trace
	if requestforgeryupload.UsesGuardedDispatcher(call, context) {
		return requestforgeryupload.GuardedDispatcherReason
	}
	if !hostOnly && requestforgeryupload.FollowsConfiguredHost(expression, context) {
		return requestforgeryupload.ConfiguredHostReason
	}
	if control.Part == "path" {
		return "The host is fixed; only the URL path is derived from input."
	}
	if reason, ok := secmisc.HopReason(*trace); ok {
		return reason
	}
	if secmisc.IsHostHeader(*trace) {
		return hostHeaderReason
	}
	return ""
}

func CheckRequestUrl(call *ast.Node, context *model.SecurityRuleContext) {
	if context.Scan.ProofOnly(ssrfRuleId) && !secexposure.FileMentions(context.File, requestPayloadReads) {
		return
	}
	client := clientCall(call, context)
	if client == nil {
		return
	}
	candidates := urlArguments(call, client, context)
	if len(candidates) == 0 || hasFilteringAgent(call, candidates, client, context) {
		return
	}
	for _, candidate := range candidates {
		var control *model.UrlControl
		if candidate.hostOnly {
			control = hostControl(candidate.expression, context)
		} else {
			control = context.Taint.UrlControl(candidate.expression)
		}
		if control == nil || (control.Part == "path" && !control.RawPathname) {
			continue
		}
		if isDestinationConstrained(call, candidate.expression, candidate.hostOnly, context) {
			continue
		}
		trace := &control.Trace
		reason := contextualReason(call, candidate.expression, candidate.hostOnly, control, context)
		// Decided from the source alone; the settings withdraw it while a contextual reason remains.
		confirmed := taintpath.IsThirdPartyControllable(trace) && !taintpath.IsRequestTarget(trace)
		details := rule.NewObject().Set("taint", trace)
		if confirmed {
			proof := confirmedConfidenceReason
			if reason == "" && isUncheckedRequestHost(call, candidate.expression, client, trace, context) {
				proof = evidence.UncheckedRequestHost
			}
			details.Set("confidence", confirmedConfidence).Set("confidenceReason", proof)
		}
		context.Report(call, ssrfRuleId, ssrfMessage(trace.Label), reason, details)
		return
	}
}

// optionsUrl is the `url` of a named options object (`axios.request(options)`) when no other field picks the host.
func optionsUrl(expression *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	var options *ast.Node
	if ast.IsIdentifier(sharedmisc.UnwrapExpression(expression)) {
		options = optionsObject(expression, context)
	}
	if options == nil {
		return expression
	}
	for _, name := range []string{"baseURL", "prefixUrl", "origin", "hostname", "host"} {
		if secmisc.PropertyValue(options, name) != nil {
			return expression
		}
	}
	for _, property := range options.Properties() {
		if ast.IsSpreadAssignment(property) &&
			context.Taint.Trace(tsx.Unreparse(property.Expression()), model.SinkKindURL, nil) != nil {
			return expression
		}
	}
	if url := effectiveOption(options, "url", context); url != nil {
		return url
	}
	return expression
}

func hostControl(expression *ast.Node, context *model.SecurityRuleContext) *model.UrlControl {
	trace := context.Taint.Trace(expression, model.SinkKindURL, nil)
	if trace == nil {
		return nil
	}
	return &model.UrlControl{Part: "host", Trace: *trace}
}
