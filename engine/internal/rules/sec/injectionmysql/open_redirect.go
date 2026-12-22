// Port of lib/security/request-forgery/open-redirect.ts.
// open-redirect: a response redirect whose target site a link can choose.
package injectionmysql

import (
	"encoding/json"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/injectionrequestforgery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestforgeryupload"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ruleId of open-redirect.ts.
const openRedirectRuleId = "open-redirect"

// message of open-redirect.ts.
func openRedirectMessage(label string) string {
	return "The redirect target comes from `" + label + "`, so a link to this endpoint can send users to any site. Require relative paths with exactly one leading `/` and no backslashes, tabs, carriage returns, or line feeds anywhere in the target, or allow only hosts from an allowlist."
}

const refererReason = "The target is the Referer header, which the user's own browser sets; confirm no page lets others choose it."

// Project helpers that check or sanitize a URL (see lib/shared/analysis/function-summaries.ts).
var validatedKinds = []string{"url"}
var refererLabel = jsre.MustCompile(`refer+er`, "i")

const requestPathReason = "The target is built from the request's own path, which starts at this site; confirm no proxy forwards absolute-form request lines."
const configuredOriginReason = "The redirect compares the parsed target origin with a configured URL and only changes query parameters. Confirm that the configured URL is the trusted site URL."
const basedParseReason = "Host checked after resolving against a base; a scheme-only target like `https:evil.com` keeps that host only on a page served over the base's scheme; confirm, or redirect to the parsed `href`."
const namedValidationReason = "The target went through a validation helper (named like valid/allow/safe/trusted/site-url/resolve-redirect) before the redirect; confirm it rejects other hosts."

// CodeQL's third-party-controllable input: a link or a cross-site form chooses it for the visitor.
const confirmedConfidence = "confirmed"
const confirmedConfidenceReason = "The target comes from the request's URL, query, route parameters or body, which a link or form on another site chooses, and no check Loadwise recognises clears it before the redirect."

// A helper whose name says it validates or allowlists, such as `isValidReturnTo` or
// `resolveLoginRedirect`.
var validationName = jsre.MustCompile(`valid|allow|safe|trusted|siteurl|sameorigin|resolve\w*redirect`, "i")
var substringChecks = stringSet("includes", "indexOf")

// Modules whose `redirect(url)` export sends a redirect response.
var redirectModules = stringSet(
	"@remix-run/node",
	"@remix-run/server-runtime",
	"@remix-run/cloudflare",
	"react-router",
	"react-router-dom",
	"next/navigation",
)
var headerSetters = stringSet("setHeader", "header", "set", "append")

// strip is `stripExpression as strip` of bindings.ts.
func strip(node *ast.Node) *ast.Node {
	return securitybindings.StripExpression(node)
}

func isNumeric(node *ast.Node, typeChecker *checker.Checker) bool {
	value := strip(node)
	if ast.IsNumericLiteral(value) {
		return true
	}
	return typeChecker.GetTypeAtLocation(value).Flags()&checker.TypeFlagsNumberLike != 0
}

// `res.redirect(url)`, `res.redirect(301, url)` and Fastify 5's `reply.redirect(url, 301)`. Nil for undefined.
func redirectTarget(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	first := astkit.Argument(call, 0)
	second := astkit.Argument(call, 1)
	if first == nil {
		return nil
	}
	if second != nil && isNumeric(first, typeChecker) {
		return second
	}
	return first
}

func isLocationName(node *ast.Node) bool {
	value := strip(node)
	return value != nil && ast.IsStringLiteralLike(value) && jskit.ToLowerCase(value.Text()) == "location"
}

func locationHeader(headers *ast.Node) *ast.Node {
	literal := strip(headers)
	if literal == nil || !ast.IsObjectLiteralExpression(literal) {
		return nil
	}
	for _, property := range literal.Properties() {
		if name, ok := secmisc.NameText(property.Name()); !ok || jskit.ToLowerCase(name) != "location" {
			continue
		}
		if ast.IsPropertyAssignment(property) {
			return tsx.Unreparse(property.Initializer())
		}
		if ast.IsShorthandPropertyAssignment(property) {
			return property.Name()
		}
	}
	return nil
}

// The redirect target of a call, or undefined (nil) when the call is not a redirect.
func targetOf(call *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	callee := strip(tsx.Unreparse(call.Expression()))
	if ast.IsIdentifier(callee) {
		binding := securitybindings.ImportedFrom(callee, context.Checker)
		if binding != nil && redirectModules[binding.Module] && binding.Exported != nil && *binding.Exported == "redirect" {
			return astkit.Argument(call, 0)
		}
		return nil
	}
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	method := callee.Name().Text()
	receiver := strip(tsx.Unreparse(callee.Expression()))
	if method == "redirect" && ast.IsIdentifier(receiver) {
		if receiver.Text() == "Response" && coresyntaxast.IsGlobalIdentifier(receiver, context.Checker) {
			return astkit.Argument(call, 0)
		}
		binding := securitybindings.ImportedFrom(receiver, context.Checker)
		if binding != nil && binding.Module == "next/server" && binding.Exported != nil && *binding.Exported == "NextResponse" {
			return astkit.Argument(call, 0)
		}
	}
	if !secmisc.IsResponseReceiver(receiver) {
		return nil
	}
	if method == "redirect" {
		return redirectTarget(call, context.Checker)
	}
	if method == "location" {
		return astkit.Argument(call, 0)
	}
	if headerSetters[method] && isLocationName(astkit.Argument(call, 0)) {
		return astkit.Argument(call, 1)
	}
	if method == "writeHead" {
		arguments := tsx.Arguments(call)
		if len(arguments) == 0 {
			return locationHeader(nil)
		}
		return locationHeader(tsx.Unreparse(arguments[len(arguments)-1]))
	}
	return nil
}

// A NestJS handler decorated with `@Redirect()` redirects to the `url` it returns.
func nestRedirectTarget(statement *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	var value *ast.Node
	if statement.Expression() != nil {
		value = strip(tsx.Unreparse(statement.Expression()))
	}
	if value == nil || !ast.IsObjectLiteralExpression(value) {
		return nil
	}
	method := tsx.FindAncestor(statement, ast.IsFunctionLike)
	if method == nil || !ast.IsMethodDeclaration(method) {
		return nil
	}
	decorated := false
	for _, decorator := range method.Decorators() {
		call := tsx.Unreparse(decorator.Expression())
		if !ast.IsCallExpression(call) || !ast.IsIdentifier(tsx.Unreparse(call.Expression())) {
			continue
		}
		binding := securitybindings.ImportedFrom(tsx.Unreparse(call.Expression()), context.Checker)
		if binding != nil && binding.Module == "@nestjs/common" && binding.Exported != nil && *binding.Exported == "Redirect" {
			decorated = true
			break
		}
	}
	if decorated {
		return secmisc.PropertyValue(value, "url")
	}
	return nil
}

var pathPrefixPattern = jsre.MustCompile(`^\/\^\[((?:\\[\\/trns]|\/)+)\]\+\/[dgimsuy]*$`, "")
var pathPrefixMember = jsre.MustCompile(`\\.|[^\\]`, "g")

// URL parsing discards tabs and line breaks before interpreting leading slashes.
func stripsPathPrefix(pattern string) bool {
	match := pathPrefixPattern.Exec(pattern)
	if match == nil {
		return false
	}
	group, _ := match.Group(1)
	members := map[string]bool{}
	for _, memberMatch := range pathPrefixMember.All(group) {
		member, _ := memberMatch.Group(0)
		members[member] = true
	}
	if !members["\\\\"] || !(members["/"] || members["\\/"]) {
		return false
	}
	if members["\\s"] {
		return true
	}
	for _, member := range []string{"\\t", "\\r", "\\n"} {
		if !members[member] {
			return false
		}
	}
	return true
}

var dependencyPath = jsre.MustCompile(`[\\/]node_modules[\\/]`, "")

const maxPathHelperDepth = 4

func stripsLeadingSlashes(node *ast.Node) bool {
	call := strip(node)
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression())) {
		return false
	}
	method := tsx.Unreparse(call.Expression()).Name().Text()
	if method != "replace" && method != "replaceAll" {
		return false
	}
	var pattern, replacement *ast.Node
	if first := astkit.Argument(call, 0); first != nil {
		pattern = strip(first)
	}
	if second := astkit.Argument(call, 1); second != nil {
		replacement = strip(second)
	}
	if replacement == nil || !ast.IsStringLiteralLike(replacement) || replacement.Text() != "" {
		return false
	}
	return pattern != nil && ast.IsRegularExpressionLiteral(pattern) && stripsPathPrefix(pattern.Text())
}

// A fixed path segment or a slash followed by a path with all leading separators removed. A value that
// begins with a call to a fixed-path helper (`${environmentPath(env)}/runs`) starts with that helper's path.
func startsWithFixedPath(node *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	value := strip(node)
	if ast.IsStringLiteralLike(value) {
		return taintpath.FixesUrlHost(value.Text())
	}
	if ast.IsTemplateExpression(value) {
		template := value.AsTemplateExpression()
		return taintpath.FixesUrlHost(template.Head.Text()) ||
			startsWithFixedConstant(value, context) ||
			(template.Head.Text() == "" &&
				isFixedPathHelperCall(tsx.Unreparse(template.TemplateSpans.Nodes[0].AsTemplateSpan().Expression), context, depth+1))
	}
	if ast.IsCallExpression(value) {
		return isFixedPathHelperCall(value, context, depth+1)
	}
	if !ast.IsBinaryExpression(value) || value.AsBinaryExpression().OperatorToken.Kind != ast.KindPlusToken {
		return false
	}
	binary := value.AsBinaryExpression()
	left := strip(tsx.Unreparse(binary.Left))
	isBareSlash := ast.IsStringLiteralLike(left) && left.Text() == "/"
	return startsWithFixedPath(left, context, depth) || (isBareSlash && stripsLeadingSlashes(tsx.Unreparse(binary.Right)))
}

var schemeSinglePathPattern = jsre.MustCompile(`^[a-z][a-z\d+.-]*:\/[^/\\\s]`, "i")
var schemeAuthorityPattern = jsre.MustCompile(`^[a-z][a-z\d+.-]*:\/\/(.*)$`, "is")

// A literal base and the fixed text before the next substitution must reach a path, query or
// fragment before the destination is fixed.
func startsWithFixedConstant(template *ast.Node, context *model.SecurityRuleContext) bool {
	templateExpression := template.AsTemplateExpression()
	if templateExpression.Head.Text() != "" {
		return false
	}
	firstSpan := templateExpression.TemplateSpans.Nodes[0].AsTemplateSpan()
	first := strip(tsx.Unreparse(firstSpan.Expression))
	if !ast.IsIdentifier(first) {
		return false
	}
	typeChecker := context.Checker
	symbol := typeChecker.GetSymbolAtLocation(first)
	var declaration *ast.Node
	if symbol != nil {
		resolved := symbol
		if symbol.Flags&ast.SymbolFlagsAlias != 0 {
			resolved = typeChecker.GetAliasedSymbol(symbol)
		}
		if resolved != nil {
			declaration = resolved.ValueDeclaration
		}
	}
	var initializer *ast.Node
	if declaration != nil && ast.IsVariableDeclaration(declaration) && coresyntaxast.HasBitFlag(tsx.Parent(declaration).Flags, ast.NodeFlagsConst) {
		initializer = declaration.Initializer()
	}
	var literal *ast.Node
	if initializer != nil {
		literal = strip(tsx.Unreparse(initializer))
	}
	if literal == nil || !ast.IsStringLiteralLike(literal) {
		return false
	}
	prefix := literal.Text() + firstSpan.Literal.Text()
	if taintpath.FixesUrlHost(prefix) {
		return true
	}
	if schemeSinglePathPattern.Test(prefix) {
		if host, ok := parseUrlHost(prefix); ok && host == "" {
			return true
		}
	}
	authority := schemeAuthorityPattern.Exec(prefix)
	if authority == nil {
		return false
	}
	host, canParse := parseUrlHost(prefix)
	if !canParse {
		return false
	}
	authorityText, _ := authority.Group(1)
	// In a custom deep link the first slash past an empty authority already starts its path.
	if strings.HasPrefix(authorityText, "/") && host == "" {
		return true
	}
	return strings.ContainsAny(strings.TrimLeft(authorityText, "/"), "/?#")
}

// returnedExpressions of open-redirect.ts: the TypeScript's `(Expression | undefined)[]`, with nil for a bare `return`.
func returnedExpressions(declaration *ast.Node) []*ast.Node {
	body := declaration.Body()
	if body == nil {
		return []*ast.Node{}
	}
	body = tsx.Unreparse(body)
	if !ast.IsBlock(body) {
		return []*ast.Node{body}
	}
	found := []*ast.Node{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsReturnStatement(node) {
			found = append(found, tsx.Unreparse(node.Expression()))
		}
		if !ast.IsFunctionLike(node) {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(body)
	return found
}

// `res.redirect(formatPath(next))`: a same-project helper whose every return is a fixed-prefix path,
// followed through at most `maxPathHelperDepth` nested helpers.
func isFixedPathHelperCall(target *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	call := strip(target)
	if !ast.IsCallExpression(call) || depth > maxPathHelperDepth {
		return false
	}
	var declaration *ast.Node
	if signature := context.Checker.GetResolvedSignature(call); signature != nil {
		declaration = signature.Declaration()
	}
	if declaration == nil || !ast.IsFunctionLike(declaration) {
		return false
	}
	file := ast.GetSourceFileOfNode(declaration)
	if file.IsDeclarationFile || dependencyPath.Test(file.FileName()) {
		return false
	}
	returned := returnedExpressions(declaration)
	if len(returned) == 0 {
		return false
	}
	for _, expression := range returned {
		if expression == nil || !startsWithFixedPath(expression, context, depth) {
			return false
		}
	}
	return true
}

func identifierSymbols(expression *ast.Node, typeChecker *checker.Checker) map[*ast.Symbol]bool {
	symbols := map[*ast.Symbol]bool{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsIdentifier(node) {
			parent := tsx.Parent(node)
			isMemberName := parent != nil && ast.IsPropertyAccessExpression(parent) && parent.Name() == node
			if !isMemberName {
				if symbol := typeChecker.GetSymbolAtLocation(node); symbol != nil {
					symbols[symbol] = true
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(expression)
	return symbols
}

func isParameterOf(node *ast.Node, declaration *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(node) {
		return false
	}
	symbolDeclaration := astkit.ValueDeclaration(node, typeChecker)
	if symbolDeclaration == nil {
		return false
	}
	for _, parameter := range tsx.Parameters(declaration) {
		if parameter == symbolDeclaration {
			return true
		}
	}
	return false
}

// `.includes(allowed)` on the URL parameter itself also accepts
// `https://evil.com/?https://allowed.com`.
func usesSubstringCheck(call *ast.Node, typeChecker *checker.Checker) bool {
	var declaration *ast.Node
	if signature := typeChecker.GetResolvedSignature(call); signature != nil {
		declaration = signature.Declaration()
	}
	if declaration == nil || !ast.IsFunctionLike(declaration) {
		return false
	}
	body := declaration.Body()
	if body == nil {
		return false
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) {
			callee := tsx.Unreparse(node.Expression())
			if ast.IsPropertyAccessExpression(callee) {
				receiver := strip(tsx.Unreparse(callee.Expression()))
				if substringChecks[callee.Name().Text()] && isParameterOf(receiver, declaration, typeChecker) {
					return true
				}
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(body)
}

// assignedSymbol returns nil for undefined.
func assignedSymbol(call *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	parent := tsx.Parent(call)
	if ast.IsVariableDeclaration(parent) && ast.IsIdentifier(parent.Name()) {
		return typeChecker.GetSymbolAtLocation(parent.Name())
	}
	if ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		left := tsx.Unreparse(parent.AsBinaryExpression().Left)
		if ast.IsIdentifier(left) {
			return typeChecker.GetSymbolAtLocation(left)
		}
	}
	return nil
}

// Whether, before the redirect, a helper named like a validator received the target's value or
// produced it.
func isPassedToNamedValidator(sink *ast.Node, target *ast.Node, typeChecker *checker.Checker) bool {
	targetSymbols := identifierSymbols(target, typeChecker)
	scope := secmisc.ScopeOf(sink)
	file := ast.GetSourceFileOfNode(sink)
	sinkStart := tsx.Start(file, sink)
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if tsx.Start(file, node) >= sinkStart {
			return false
		}
		if ast.IsCallExpression(node) {
			calleeName, _ := secmisc.CalleeName(node)
			if validationName.Test(calleeName) && !usesSubstringCheck(node, typeChecker) {
				assigned := assignedSymbol(node, typeChecker)
				producesTarget := assigned != nil && targetSymbols[assigned]
				receivesTarget := false
				for _, argument := range astkit.Arguments(node) {
					for symbol := range identifierSymbols(argument, typeChecker) {
						if targetSymbols[symbol] {
							receivesTarget = true
						}
					}
				}
				if producesTarget || receivesTarget {
					return true
				}
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(scope)
}

// contextualReasonFor returns "" for undefined.
func contextualReasonFor(node *ast.Node, target *ast.Node, trace *model.Trace, context *model.SecurityRuleContext) string {
	if isPassedToNamedValidator(node, target, context.Checker) {
		return namedValidationReason
	}
	if injectionrequestforgery.RequestPathLabel.Test(trace.Label) && injectionrequestforgery.RequestPathStartsOnSite(node, target, trace, context) {
		return requestPathReason
	}
	return ""
}

var originFields = stringSet("origin", "hostname", "host")

// Only a parse without a base describes the raw target: `https:evil.com` keeps an `https:` base's
// host but leaves the site from an `http:` page.
type targetParse string

const (
	targetParseRaw   targetParse = "raw"
	targetParseBased targetParse = "based"
)

// `new URL(target)`, `new URL(target, undefined)` and `new URL(target, void 0)` have no base.
func hasNoBase(base *ast.Node, typeChecker *checker.Checker) bool {
	value := strip(base)
	return value == nil || ast.IsVoidExpression(value) || coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker)
}

func acceptsParse(accepted []targetParse, parse targetParse) bool {
	for _, candidate := range accepted {
		if candidate == parse {
			return true
		}
	}
	return false
}

func parsesTarget(node *ast.Node, target *ast.Node, typeChecker *checker.Checker, accepted []targetParse) bool {
	parsed := strip(node)
	if parsed == nil || !ast.IsNewExpression(parsed) {
		return false
	}
	if !taintpath.IsUrlConstructor(strip(tsx.Unreparse(parsed.Expression())), typeChecker, "URL") {
		return false
	}
	if !secmisc.SameValue(astkit.Argument(parsed, 0), target, typeChecker) {
		return false
	}
	parse := targetParseBased
	if hasNoBase(astkit.Argument(parsed, 1), typeChecker) {
		parse = targetParseRaw
	}
	return acceptsParse(accepted, parse)
}

func originPropertyMatchesTarget(side *ast.Node, target *ast.Node, sink *ast.Node, typeChecker *checker.Checker, accepted []targetParse) bool {
	if ast.IsIdentifier(side) {
		declaration := astkit.ValueDeclaration(side, typeChecker)
		if declaration == nil || !ast.IsBindingElement(declaration) || !ast.IsObjectBindingPattern(tsx.Parent(declaration)) {
			return false
		}
		var field string
		hasField := false
		if propertyName := declaration.PropertyName(); propertyName != nil {
			field, hasField = coresyntaxast.StaticPropertyName(propertyName, nil)
		} else {
			field, hasField = side.Text(), true
		}
		variable := tsx.Parent(tsx.Parent(declaration))
		return hasField &&
			originFields[field] &&
			ast.IsVariableDeclaration(variable) &&
			coresyntaxast.HasBitFlag(tsx.Parent(variable).Flags, ast.NodeFlagsConst) &&
			parsesTarget(variable.Initializer(), target, typeChecker, accepted)
	}
	if !ast.IsPropertyAccessExpression(side) || !originFields[side.Name().Text()] {
		return false
	}
	receiver := strip(tsx.Unreparse(side.Expression()))
	if !ast.IsIdentifier(receiver) {
		return parsesTarget(receiver, target, typeChecker, accepted)
	}
	parsed := secmisc.StableIdentifier(receiver, sink, typeChecker, true)
	if parsed == nil || queryloopsguard.UrlReferenceEscapes(sink, parsed, typeChecker) {
		return false
	}
	var initializer *ast.Node
	if declaration := secmisc.ConstantDeclaration(parsed, typeChecker); declaration != nil {
		initializer = declaration.Initializer()
	}
	return parsesTarget(initializer, target, typeChecker, accepted)
}

// `url`, `url.href` and `url.toString()`: the parsed URL whose host a guard may have checked.
func parsedUrlTarget(target *ast.Node) *ast.Node {
	value := strip(target)
	if ast.IsPropertyAccessExpression(value) && value.Name().Text() == "href" {
		return tsx.Unreparse(value.Expression())
	}
	if ast.IsCallExpression(value) && len(tsx.Arguments(value)) == 0 {
		callee := tsx.Unreparse(value.Expression())
		if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "toString" {
			return tsx.Unreparse(callee.Expression())
		}
	}
	return value
}

func usesInlineHostCollection(condition *ast.Node, typeChecker *checker.Checker) bool {
	callee := strip(tsx.Unreparse(condition.Expression()))
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	receiver := strip(tsx.Unreparse(callee.Expression()))
	if callee.Name().Text() == "includes" {
		return ast.IsArrayLiteralExpression(receiver)
	}
	if callee.Name().Text() != "has" || !ast.IsNewExpression(receiver) {
		return false
	}
	constructor := strip(tsx.Unreparse(receiver.Expression()))
	return ast.IsIdentifier(constructor) && constructor.Text() == "Set" && coresyntaxast.IsGlobalIdentifier(constructor, typeChecker)
}

func hasParsedOriginGuard(sink *ast.Node, target *ast.Node, typeChecker *checker.Checker, accepted []targetParse) bool {
	value := secmisc.StableIdentifier(target, sink, typeChecker, false)
	if value == nil {
		return false
	}
	return taintpath.IsGuardedByCondition(sink, func(condition *ast.Node, truth bool) bool {
		if ast.IsCallExpression(condition) && !usesInlineHostCollection(condition, typeChecker) {
			return false
		}
		return queryloopsguard.CheckedAgainstLiteral(
			condition,
			truth,
			func(side *ast.Node) bool {
				return originPropertyMatchesTarget(strip(side), value, sink, typeChecker, accepted)
			},
			typeChecker,
		)
	})
}

// trustedBindingEntry is one `security.trustedBindings` entry as Node sent it; a member the JSON lacks is nil, which
// never equals the string of an import.
type trustedBindingEntry struct {
	Module *string `json:"module"`
	Export *string `json:"export"`
	Use    *string `json:"use"`
}

// configuredTrustedBindings is `context.policy?.security?.trustedBindings`.
// TODO(H-security-bindings): securitybindings keeps this reader unexported (trustedBindingsOf); export it and drop
// this copy.
func configuredTrustedBindings(policy *rule.Policy) []trustedBindingEntry {
	if policy == nil {
		return nil
	}
	raw, ok := policy.Data["security"]
	if !ok {
		return nil
	}
	var security struct {
		TrustedBindings []trustedBindingEntry `json:"trustedBindings"`
	}
	if json.Unmarshal(raw, &security) != nil {
		return nil
	}
	return security.TrustedBindings
}

// configuredPredicate returns nil for undefined.
func configuredPredicate(sink *ast.Node, target *ast.Node, context *model.SecurityRuleContext) *model.TrustedSecurityBinding {
	bindings := configuredTrustedBindings(context.Scan.Policy)
	if len(bindings) == 0 {
		return nil
	}
	value := secmisc.StableIdentifier(target, sink, context.Checker, false)
	if value == nil {
		return nil
	}
	for _, binding := range bindings {
		if binding.Use == nil || *binding.Use != string(model.TrustedBindingUseRedirectTargetPredicate) {
			continue
		}
		guarded := taintpath.IsGuardedByCondition(sink, func(condition *ast.Node, truth bool) bool {
			if !truth || !ast.IsCallExpression(condition) || ast.IsOptionalChain(condition) ||
				len(tsx.Arguments(condition)) != 1 ||
				!secmisc.SameValue(astkit.Argument(condition, 0), value, context.Checker) {
				return false
			}
			found := securitybindings.TrustedBindingAt(tsx.Unreparse(condition.Expression()), model.TrustedBindingUseRedirectTargetPredicate, context)
			// `trustedBindingAt(...) === binding`: the lookup returns the first entry of the same module, export and use.
			return found != nil && binding.Module != nil && binding.Export != nil &&
				found.Module == *binding.Module && found.Export == *binding.Export
		})
		if guarded && binding.Module != nil && binding.Export != nil {
			return &model.TrustedSecurityBinding{Module: *binding.Module, Export: *binding.Export, Use: model.TrustedBindingUseRedirectTargetPredicate}
		}
	}
	return nil
}

// The branches of `ok ? next : '/'`, written in the redirect call or in the const it reads. A const
// already followed on this path is not followed again, so declarations that read each other end.
func conditionalBranches(target *ast.Node, typeChecker *checker.Checker, visited map[*ast.Node]bool) (branches []*ast.Node, ok bool) {
	value := strip(target)
	if ast.IsIdentifier(value) {
		declaration := secmisc.ConstantDeclaration(value, typeChecker)
		if declaration != nil && visited[declaration] {
			return nil, false
		}
		if declaration != nil {
			visited[declaration] = true
		}
		if declaration != nil && declaration.Initializer() != nil {
			value = strip(tsx.Unreparse(declaration.Initializer()))
		}
	}
	if ast.IsConditionalExpression(value) {
		conditional := value.AsConditionalExpression()
		return []*ast.Node{tsx.Unreparse(conditional.WhenTrue), tsx.Unreparse(conditional.WhenFalse)}, true
	}
	return nil, false
}

func wholeTargetTrace(site *ast.Node, target *ast.Node, context *model.SecurityRuleContext) *model.Trace {
	if startsWithFixedPath(target, context, 0) || isFixedPathHelperCall(target, context, 0) {
		return nil
	}
	control := context.Taint.UrlControl(target)
	if control == nil || (control.Part == "path" && !control.RawPathname) {
		return nil
	}
	trace := &control.Trace
	// The victim's browser sends its own Host header, so a host taken from it cannot point elsewhere.
	if secmisc.IsHostHeader(*trace) {
		return nil
	}
	if injectionrequestforgery.IsOwnRoutePath(site, target, trace, context) || injectionrequestforgery.IsPathOnRequestOrigin(target, context) {
		return nil
	}
	if queryloopsguard.IsRelativeRedirect(site, target, context) ||
		queryloopsguard.IsProjectValidated(site, target, validatedKinds, context) ||
		hasParsedOriginGuard(site, target, context.Checker, []targetParse{targetParseRaw}) ||
		requestforgeryupload.IsParsedHostAllowlisted(site, target, context.Checker) ||
		queryloopsguard.IsAllowedHost(site, parsedUrlTarget(target), context, false, usesInlineHostCollection) ||
		isFixedQueryOnlyRedirect(site, target, context) {
		return nil
	}
	return trace
}

// isFixedQueryOnlyRedirect is `queryOnlyRedirect(site, target, context) === 'fixed'`.
func isFixedQueryOnlyRedirect(site *ast.Node, target *ast.Node, context *model.SecurityRuleContext) bool {
	proof, ok := injectionrequestforgery.QueryOnlyRedirect(site, target, context)
	return ok && proof == injectionrequestforgery.OriginProofFixed
}

// The taint trace of a target a link can still point off-site, judged at `site`. A target that a
// check before `site` does not clear is split into its conditional branches, each judged at its own
// position, so the condition guarding a branch counts as a check.
func unguardedTrace(site *ast.Node, target *ast.Node, context *model.SecurityRuleContext, visited map[*ast.Node]bool) *model.Trace {
	trace := wholeTargetTrace(site, target, context)
	if trace == nil {
		return nil
	}
	branches, hasBranches := conditionalBranches(target, context.Checker, visited)
	if !hasBranches {
		return trace
	}
	for _, branch := range branches {
		visitedCopy := make(map[*ast.Node]bool, len(visited))
		for declaration := range visited {
			visitedCopy[declaration] = true
		}
		branchTrace := unguardedTrace(branch, branch, context, visitedCopy)
		if branchTrace != nil {
			return branchTrace
		}
	}
	return nil
}

func reportTarget(node *ast.Node, target *ast.Node, context *model.SecurityRuleContext) {
	trace := unguardedTrace(node, target, context, map[*ast.Node]bool{})
	if trace == nil {
		return
	}
	queryProof, hasQueryProof := injectionrequestforgery.QueryOnlyRedirect(node, target, context)
	var reason string
	if hasQueryProof && queryProof == injectionrequestforgery.OriginProofConfigured {
		reason = configuredOriginReason
	} else if hasParsedOriginGuard(node, target, context.Checker, []targetParse{targetParseBased}) {
		reason = basedParseReason
	} else if hop, hasHop := secmisc.HopReason(*trace); hasHop {
		reason = hop
	} else if refererLabel.Test(trace.Label) {
		reason = refererReason
	} else {
		reason = contextualReasonFor(node, target, trace, context)
	}
	predicate := configuredPredicate(node, target, context)
	guidance := securitybindings.WithBindingGuidance(
		openRedirectMessage(trace.Label),
		predicate,
		"is checked before this redirect. Verify that it rejects destinations outside the allowed origins.",
	)
	advice := guidance
	if reason == "" && injectionrequestforgery.UsesRequestPathBinding(context.Scan.CurrentDirectory, trace) {
		advice = guidance + " Removing the query string does not constrain the redirect origin."
	}
	// Decided from the source and the configured predicate alone: the settings withdraw it while a
	// contextual reason remains, so a reason a later stage clears does not lose it. A configured
	// predicate checks the target, so the site is not proven open. Request data that only selects a stored record, or
	// that follows a stored value in the target, does not choose the site.
	confirmed := predicate == nil && taintpath.IsThirdPartyControllable(trace) && injectionrequestforgery.RequestDecidesTarget(target, context)
	details := rule.NewObject().Set("taint", trace)
	if confirmed {
		details.Set("confidence", confirmedConfidence).Set("confidenceReason", confirmedConfidenceReason)
	}
	context.Report(node, openRedirectRuleId, advice, reason, details)
}

// CheckRedirectCall is checkRedirectCall of open-redirect.ts.
func CheckRedirectCall(call *ast.Node, context *model.SecurityRuleContext) {
	target := targetOf(call, context)
	if target == nil {
		target = injectionrequestforgery.FrameworkRedirectTarget(call, context.Checker)
	}
	if target != nil {
		reportTarget(call, target, context)
	}
}

// CheckNestRedirect is checkNestRedirect of open-redirect.ts (statement is a ReturnStatement).
func CheckNestRedirect(statement *ast.Node, context *model.SecurityRuleContext) {
	target := nestRedirectTarget(statement, context)
	if target != nil {
		reportTarget(statement, target, context)
	}
}
