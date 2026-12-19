// Port of lib/security/request-forgery/rewritten-origin.ts.
package requestforgeryrootcookie

import (
	"net/netip"
	"strconv"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/queryloopsguard"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintpath"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var originFields = map[string]bool{"protocol": true, "host": true, "hostname": true, "port": true}

var httpSchemePrefix = jsre.MustCompile(`^https?:`, "i")
var loaderRequestTypePattern = jsre.MustCompile(`^Loader(?:Function)?Args$`, "")
var actionRequestTypePattern = jsre.MustCompile(`^Action(?:Function)?Args$`, "")
var hostWithPortPattern = jsre.MustCompile(`^(?:[\w.-]+|\[[\da-f:]+\]):\d+$`, "i")

func unwrappedUrlIdentifier(expression *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	current := strip(expression)
	if ast.IsCallExpression(current) &&
		ast.IsPropertyAccessExpression(expressionOf(current)) &&
		expressionOf(current).Name().Text() == "toString" &&
		len(argumentsOf(current)) == 0 {
		current = strip(expressionOf(expressionOf(current)))
	} else if ast.IsPropertyAccessExpression(current) && current.Name().Text() == "href" {
		current = strip(expressionOf(current))
	} else if ast.IsCallExpression(current) && len(argumentsOf(current)) == 1 {
		callee := strip(expressionOf(current))
		if ast.IsIdentifier(callee) && callee.Text() == "String" && coresyntaxast.IsGlobalIdentifier(callee, context.Checker) {
			current = strip(argumentAt(current, 0))
		}
	}
	if current != nil && ast.IsIdentifier(current) {
		return current
	}
	return nil
}

// isMemberOf: `url.host` or `url['host']` (any member access) on the tracked `URL` binding itself.
func isMemberOf(node *ast.Node, symbol *ast.Symbol, context *model.SecurityRuleContext) bool {
	if !ast.IsPropertyAccessExpression(node) && !ast.IsElementAccessExpression(node) {
		return false
	}
	receiver := strip(expressionOf(node))
	return ast.IsIdentifier(receiver) && context.Checker.GetSymbolAtLocation(receiver) == symbol
}

func assignsToUrl(call *ast.Node, symbol *ast.Symbol, context *model.SecurityRuleContext) bool {
	callee := strip(expressionOf(call))
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	if name, known := coresyntaxast.StaticMemberName(callee); !known || name != "assign" ||
		!coresyntaxast.IsUnshadowedGlobal(strip(expressionOf(callee)), "Object", context.Checker) {
		return false
	}
	target := strip(argumentAt(call, 0))
	return len(argumentsOf(call)) > 1 && ast.IsIdentifier(target) && context.Checker.GetSymbolAtLocation(target) == symbol
}

// routeRequestParameter: the router supplies an HTTP Request to server loaders and actions. A Request annotation
// alone does not prove this, since a caller can construct a Request with another scheme.
func routeRequestParameter(parameter *ast.Node) bool {
	handler := tsx.Parent(parameter)
	if !ast.IsFunctionDeclaration(handler) {
		return false
	}
	handlerParameters := tsx.Parameters(handler)
	if len(handlerParameters) == 0 || handlerParameters[0] != parameter || parameter.Initializer() != nil {
		return false
	}
	if ast.GetCombinedModifierFlags(handler)&ast.ModifierFlagsExport == 0 {
		return false
	}
	declaredType := tsx.DeclaredType(parameter)
	if declaredType == nil || !ast.IsTypeReferenceNode(declaredType) {
		return false
	}
	name := declaredType.AsTypeReferenceNode().TypeName
	var typeText string
	if ast.IsIdentifier(name) {
		typeText = name.Text()
	} else {
		typeText = name.AsQualifiedName().Right.Text()
	}
	handlerName := handler.Name()
	return (handlerName != nil && handlerName.Text() == "loader" && loaderRequestTypePattern.Test(typeText)) ||
		(handlerName != nil && handlerName.Text() == "action" && actionRequestTypePattern.Test(typeText))
}

func routeRequest(argument *ast.Node, context *model.SecurityRuleContext) bool {
	typeChecker := context.Checker
	if !ast.IsIdentifier(argument) {
		return false
	}
	binding := valueDeclarationOf(typeChecker, argument)
	if binding == nil || !ast.IsBindingElement(binding) ||
		binding.Initializer() != nil || binding.AsBindingElement().DotDotDotToken != nil {
		return false
	}
	field := binding.AsBindingElement().PropertyName
	if field == nil {
		field = binding.Name()
	}
	parameter := binding.Parent.Parent
	if !ast.IsIdentifier(field) || field.Text() != "request" || !ast.IsParameterDeclaration(parameter) {
		return false
	}
	if !routeRequestParameter(parameter) || !ast.IsIdentifier(binding.Name()) {
		return false
	}
	references := coresyntaxast.ReferencesOf(binding.Name(), tsx.Parent(parameter), typeChecker)
	return len(references) == 1 && references[0] == argument
}

func fromRouteRequest(input *ast.Node, context *model.SecurityRuleContext) bool {
	typeChecker := context.Checker
	if !ast.IsPropertyAccessExpression(input) || input.Name().Text() != "url" {
		return false
	}
	receiver := expressionOf(input)
	if routeRequest(receiver, context) {
		return true
	}
	if !ast.IsIdentifier(receiver) {
		return false
	}
	parameter := valueDeclarationOf(typeChecker, receiver)
	if parameter == nil || !ast.IsParameterDeclaration(parameter) || !ast.IsIdentifier(parameter.Name()) {
		return false
	}
	helper := tsx.Parent(parameter)
	if !ast.IsArrowFunction(helper) {
		return false
	}
	helperParameters := tsx.Parameters(helper)
	if len(helperParameters) == 0 || helperParameters[0] != parameter {
		return false
	}
	reads := coresyntaxast.ReferencesOf(parameter.Name(), helper, typeChecker)
	if len(reads) == 0 || reads[0] != receiver {
		return false
	}
	for _, read := range reads {
		readParent := tsx.Parent(read)
		if !ast.IsPropertyAccessExpression(readParent) || expressionOf(readParent) != read {
			return false
		}
	}
	declaration := tsx.Parent(helper)
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	if ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsExport != 0 {
		return false
	}
	uses := coresyntaxast.ReferencesOf(declaration.Name(), ast.GetSourceFileOfNode(declaration).AsNode(), typeChecker)
	if len(uses) == 0 {
		return false
	}
	for _, use := range uses {
		call := tsx.Parent(use)
		if !ast.IsCallExpression(call) || expressionOf(call) != use || len(argumentsOf(call)) == 0 ||
			!routeRequest(argumentAt(call, 0), context) {
			return false
		}
	}
	return true
}

func routeUrlInput(input *ast.Node, context *model.SecurityRuleContext) bool {
	typeChecker := context.Checker
	if !ast.IsIdentifier(input) {
		return fromRouteRequest(input, context)
	}
	original := sharedmisc.ConstInitializer(input, typeChecker)
	if original == nil || !ast.IsNewExpression(original) ||
		!taintpath.IsUrlConstructor(strip(expressionOf(original)), typeChecker, "URL") {
		return false
	}
	source := argumentAt(original, 0)
	if source == nil || !fromRouteRequest(source, context) || queryloopsguard.UrlReferenceEscapes(input, input, typeChecker) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(input)
	return symbol != nil && !hasTaintedOriginWrite(secmisc.ScopeOf(input), symbol, context)
}

// hasHttpScheme: setting the protocol cannot turn a non-special URL into an HTTP URL. An arbitrary input
// can also override a constructor's fixed base, so only the first argument or a guard proves it.
func hasHttpScheme(initializer *ast.Node, call *ast.Node, symbol *ast.Symbol, context *model.SecurityRuleContext) bool {
	input := strip(argumentAt(initializer, 0))
	if input != nil && (ast.IsStringLiteralLike(input) || ast.IsTemplateExpression(input)) {
		var prefix string
		if ast.IsTemplateExpression(input) {
			prefix = input.AsTemplateExpression().Head.Text()
		} else {
			prefix = input.Text()
		}
		if httpSchemePrefix.Test(prefix) {
			return true
		}
	}
	if input != nil && routeUrlInput(input, context) {
		return true
	}
	return taintpath.IsGuardedByCondition(call, func(condition *ast.Node, truth bool) bool {
		expected := ast.KindExclamationEqualsEqualsToken
		if truth {
			expected = ast.KindEqualsEqualsEqualsToken
		}
		if !ast.IsBinaryExpression(condition) || condition.AsBinaryExpression().OperatorToken.Kind != expected {
			return false
		}
		left := strip(condition.AsBinaryExpression().Left)
		right := strip(condition.AsBinaryExpression().Right)
		if !isMemberOf(left, symbol, context) {
			return false
		}
		name, known := coresyntaxast.StaticMemberName(left)
		return known && name == "protocol" &&
			ast.IsStringLiteralLike(right) &&
			(right.Text() == "https:" || right.Text() == "http:")
	})
}

func hasTaintedOriginWrite(scope *ast.Node, symbol *ast.Symbol, context *model.SecurityRuleContext) bool {
	tainted := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if tainted {
			return
		}
		if ast.IsCallExpression(node) && assignsToUrl(node, symbol, context) {
			tainted = true
			return
		}
		if ast.IsBinaryExpression(node) && isAssignmentToken(node.AsBinaryExpression().OperatorToken.Kind) {
			binary := node.AsBinaryExpression()
			left := strip(binary.Left)
			if isMemberOf(left, symbol, context) {
				field, known := coresyntaxast.StaticMemberName(left)
				// `url[key] = …` may name any origin field, so an unknown key keeps the finding.
				if !known && ast.IsElementAccessExpression(left) {
					tainted = true
					return
				}
				if known &&
					(field == "href" ||
						(originFields[field] &&
							(binary.OperatorToken.Kind != ast.KindEqualsToken ||
								context.Taint.Trace(tsx.Unreparse(binary.Right), model.SinkKindURL, nil) != nil))) {
					tainted = true
					return
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return tainted
}

// originAssignment is the `{ field, value }` of an origin-field assignment statement; ok is false where the
// TypeScript returns undefined.
func originAssignment(statement *ast.Node, symbol *ast.Symbol, context *model.SecurityRuleContext) (field string, value *ast.Node, ok bool) {
	if !ast.IsExpressionStatement(statement) {
		return "", nil, false
	}
	assignment := strip(expressionOf(statement))
	if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return "", nil, false
	}
	left := strip(assignment.AsBinaryExpression().Left)
	if !isMemberOf(left, symbol, context) {
		return "", nil, false
	}
	field, known := coresyntaxast.StaticMemberName(left)
	if known && field != "" && originFields[field] {
		return field, strip(assignment.AsBinaryExpression().Right), true
	}
	return "", nil, false
}

// includesPort: setting host without an explicit port preserves the previous port.
func includesPort(value *ast.Node) bool {
	return ast.IsStringLiteralLike(value) &&
		hostWithPortPattern.Test(value.Text()) &&
		urlCanParseHttpsAuthority(value.Text())
}

func rewritesOrigin(declaration *ast.Node, call *ast.Node, symbol *ast.Symbol, context *model.SecurityRuleContext) bool {
	block := declaration.Parent.Parent.Parent
	if !ast.IsBlock(block) || call.Pos() < declaration.End() || call.End() > block.End() {
		return false
	}
	written := map[string]bool{}
	for _, statement := range tsx.Statements(block) {
		if statement.Pos() < declaration.End() {
			continue
		}
		if statement.Pos() >= call.Pos() {
			break
		}
		field, value, ok := originAssignment(statement, symbol, context)
		if !ok {
			continue
		}
		written[field] = true
		if field == "host" && includesPort(value) {
			written["port"] = true
		}
	}
	return written["protocol"] && written["port"] && (written["host"] || written["hostname"])
}

func hasFixedRewrittenOrigin(call *ast.Node, expression *ast.Node, context *model.SecurityRuleContext) bool {
	target := unwrappedUrlIdentifier(expression, context)
	if target == nil {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(target)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if symbol == nil || declaration == nil || !ast.IsVariableDeclaration(declaration) ||
		declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	initializer := strip(declaration.Initializer())
	if initializer == nil || !ast.IsNewExpression(initializer) ||
		!taintpath.IsUrlConstructor(strip(expressionOf(initializer)), context.Checker, "URL") {
		return false
	}
	if ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(call) {
		return false
	}
	if !hasHttpScheme(initializer, call, symbol, context) {
		return false
	}
	if hasTaintedOriginWrite(secmisc.ScopeOf(declaration), symbol, context) {
		return false
	}
	return rewritesOrigin(declaration, call, symbol, context)
}

// urlCanParseHttpsAuthority is `URL.canParse('https://' + authority)` for the `host:port` texts includesPort
// passes it. The WHATWG host parser is followed for ports, bracketed IPv6 addresses, IPv4 forms and plain domains.
// Deviation: a domain label that starts with `xn--` is only checked for being non-empty, not for valid punycode.
func urlCanParseHttpsAuthority(authority string) bool {
	separator := strings.LastIndex(authority, ":")
	if separator < 0 {
		return false
	}
	host, port := authority[:separator], authority[separator+1:]
	if !validPort(port) {
		return false
	}
	if strings.HasPrefix(host, "[") {
		address, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]"))
		return err == nil && address.Is6()
	}
	return validDomainHost(strings.ToLower(host))
}

func validPort(port string) bool {
	digits := strings.TrimLeft(port, "0")
	if digits == "" {
		return true
	}
	if len(digits) > 5 {
		return false
	}
	number, err := strconv.Atoi(digits)
	return err == nil && number <= 65535
}

func validDomainHost(host string) bool {
	for _, label := range strings.Split(host, ".") {
		if label == "xn--" {
			return false
		}
	}
	if !endsInANumber(host) {
		return true
	}
	return parsesAsIPv4(host)
}

// parseIPv4Number is the IPv4 number parser of the URL standard; ok is false for failure.
func parseIPv4Number(input string) (value uint64, ok bool) {
	if input == "" {
		return 0, false
	}
	radix := 10
	if len(input) >= 2 && (input[:2] == "0x" || input[:2] == "0X") {
		input = input[2:]
		radix = 16
	} else if len(input) >= 2 && input[0] == '0' {
		input = input[1:]
		radix = 8
	}
	if input == "" {
		return 0, true
	}
	parsed, err := strconv.ParseUint(input, radix, 64)
	return parsed, err == nil
}

func endsInANumber(host string) bool {
	parts := strings.Split(host, ".")
	if parts[len(parts)-1] == "" {
		if len(parts) == 1 {
			return false
		}
		parts = parts[:len(parts)-1]
	}
	last := parts[len(parts)-1]
	if last != "" && strings.Trim(last, "0123456789") == "" {
		return true
	}
	_, ok := parseIPv4Number(last)
	return ok
}

func parsesAsIPv4(host string) bool {
	parts := strings.Split(host, ".")
	if parts[len(parts)-1] == "" && len(parts) > 1 {
		parts = parts[:len(parts)-1]
	}
	if len(parts) > 4 {
		return false
	}
	numbers := make([]uint64, len(parts))
	for index, part := range parts {
		number, ok := parseIPv4Number(part)
		if !ok {
			return false
		}
		numbers[index] = number
	}
	for _, number := range numbers[:len(numbers)-1] {
		if number > 255 {
			return false
		}
	}
	limit := uint64(1) << (8 * uint(5-len(numbers)))
	return numbers[len(numbers)-1] < limit
}
