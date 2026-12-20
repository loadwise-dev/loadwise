// Port of lib/security/request-forgery/open-redirect-query.ts.
package injectionrequestforgery

import (
	"net/netip"
	neturl "net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taint"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// OriginProof is how the origin of a query-only redirect is proven.
type OriginProof string

const (
	OriginProofFixed      OriginProof = "fixed"
	OriginProofConfigured OriginProof = "configured"
)

var queryMethods = stringSet([]string{"append", "delete", "set", "sort"})
var originReadFields = stringSet([]string{"origin", "username", "password", "pathname"})

var absoluteHttpUrl = jsre.MustCompile(`^https?:\/\/`, "i")
var configuredSourceModule = jsre.MustCompile(`(?:^|\/)(?:config|configuration|settings)$`, "")

func declarationOf(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if node == nil || !ast.IsIdentifier(node) {
		return nil
	}
	var symbol *ast.Symbol
	if parent := tsx.Parent(node); ast.IsShorthandPropertyAssignment(parent) {
		symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
	} else {
		symbol = typeChecker.GetSymbolAtLocation(node)
	}
	if symbol == nil {
		return nil
	}
	return symbol.ValueDeclaration
}

func localHelper(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	callee := strip(call.Expression())
	if !ast.IsIdentifier(callee) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(callee)
	declaration := declarationOf(callee, typeChecker)
	var initializer *ast.Node
	if constant := secmisc.ConstantDeclaration(callee, typeChecker); constant != nil {
		initializer = strip(constant.Initializer())
	}
	fn := initializer
	if fn == nil {
		fn = declaration
	}
	if symbol == nil || fn == nil || ast.GetSourceFileOfNode(fn) != ast.GetSourceFileOfNode(call) {
		return nil
	}
	if !ast.IsFunctionDeclaration(fn) && !ast.IsFunctionExpression(fn) && !ast.IsArrowFunction(fn) {
		return nil
	}
	if modifiers := fn.Modifiers(); modifiers != nil {
		for _, modifier := range modifiers.Nodes {
			if modifier.Kind == ast.KindAsyncKeyword {
				return nil
			}
		}
	}
	if bodyData := fn.BodyData(); bodyData != nil && bodyData.AsteriskToken != nil {
		return nil
	}
	for _, other := range symbol.Declarations {
		if other != fn && ast.IsFunctionDeclaration(other) && other.Body() != nil {
			return nil
		}
	}
	if taintpath.IsReassigned(ast.GetSourceFileOfNode(fn).AsNode(), symbol, typeChecker, false, nil) {
		return nil
	}
	return fn
}

func singleUrlArgument(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := strip(node)
	if value == nil || !ast.IsNewExpression(value) || !taintpath.IsUrlConstructor(strip(value.Expression()), typeChecker, "URL") {
		return nil
	}
	arguments := tsx.Arguments(value)
	if len(arguments) == 1 && !ast.IsSpreadElement(arguments[0]) {
		return strip(arguments[0])
	}
	return nil
}

func everyReference(scope *ast.Node, name *ast.Node, typeChecker *checker.Checker, permits func(reference *ast.Node) bool) bool {
	declaration := declarationOf(name, typeChecker)
	if declaration == nil {
		return false
	}
	definition := declaration.Name()
	var forbidden func(node *ast.Node) bool
	forbidden = func(node *ast.Node) bool {
		if node != definition &&
			ast.IsIdentifier(node) &&
			node.Text() == name.Text() &&
			declarationOf(node, typeChecker) == declaration {
			return !permits(node)
		}
		return tsx.ForEachChildUntil(node, forbidden)
	}
	return !forbidden(scope)
}

func everyReturn(scope *ast.Node, permits func(expression *ast.Node) bool) bool {
	found := false
	var forbidden func(node *ast.Node) bool
	forbidden = func(node *ast.Node) bool {
		if ast.IsReturnStatement(node) {
			found = true
			return !permits(strip(node.Expression()))
		}
		if !ast.IsFunctionLike(node) {
			return tsx.ForEachChildUntil(node, forbidden)
		}
		return false
	}
	return !forbidden(scope) && found
}

func queryOperation(reference *ast.Node) bool {
	query := tsx.Parent(reference)
	if !ast.IsPropertyAccessExpression(query) || tsx.Unreparse(query.Expression()) != reference || query.Name().Text() != "searchParams" {
		return false
	}
	method := tsx.Parent(query)
	if !ast.IsPropertyAccessExpression(method) || tsx.Unreparse(method.Expression()) != query || !queryMethods[method.Name().Text()] {
		return false
	}
	methodCall := tsx.Parent(method)
	return ast.IsCallExpression(methodCall) && tsx.Unreparse(methodCall.Expression()) == method
}

// indexOfNode is `parameters.indexOf(node)`.
func indexOfNode(nodes []*ast.Node, node *ast.Node) int {
	for index, candidate := range nodes {
		if candidate == node {
			return index
		}
	}
	return -1
}

// callArgumentFor is `strip(call.arguments[parameters.indexOf(parameter)])`: an index of -1 reads undefined.
func callArgumentFor(call *ast.Node, parameters []*ast.Node, parameter *ast.Node) *ast.Node {
	index := indexOfNode(parameters, parameter)
	if index < 0 {
		return nil
	}
	return strip(argumentAt(call, index))
}

func mappedInput(call *ast.Node, input *ast.Node, parameters []*ast.Node, typeChecker *checker.Checker) *ast.Node {
	binding := declarationOf(input, typeChecker)
	if binding == nil {
		return nil
	}
	if ast.IsParameterDeclaration(binding) {
		parameter := binding.AsParameterDeclaration()
		if parameter.DotDotDotToken != nil || parameter.Initializer != nil {
			return nil
		}
		return callArgumentFor(call, parameters, binding)
	}
	if !ast.IsBindingElement(binding) || !ast.IsObjectBindingPattern(tsx.Parent(binding)) {
		return nil
	}
	element := binding.AsBindingElement()
	if element.Initializer != nil || element.DotDotDotToken != nil {
		return nil
	}
	parameterNode := tsx.Parent(tsx.Parent(binding))
	if !ast.IsParameterDeclaration(parameterNode) {
		return nil
	}
	parameter := parameterNode.AsParameterDeclaration()
	if parameter.DotDotDotToken != nil || parameter.Initializer != nil {
		return nil
	}
	field, fieldKnown := secmisc.NameText(binding.PropertyNameOrName())
	argument := callArgumentFor(call, parameters, parameterNode)
	if !fieldKnown || field == "" || argument == nil || !ast.IsObjectLiteralExpression(argument) {
		return nil
	}
	fields := map[string]bool{}
	properties := argument.Properties()
	for _, property := range properties {
		text, known := secmisc.NameText(property.Name())
		if !known {
			return nil
		}
		fields[text] = true
	}
	if len(fields) != len(properties) || !fields[field] {
		return nil
	}
	return strip(secmisc.PropertyValue(argument, field))
}

func formattedInput(target *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := strip(target)
	call := value
	if ast.IsIdentifier(value) {
		call = nil
		if constant := secmisc.ConstantDeclaration(value, typeChecker); constant != nil {
			call = strip(constant.Initializer())
		}
	}
	if call == nil || !ast.IsCallExpression(call) {
		return nil
	}
	for _, argument := range tsx.Arguments(call) {
		if ast.IsSpreadElement(argument) {
			return nil
		}
	}
	fn := localHelper(call, typeChecker)
	if fn == nil || fn.Body() == nil || !ast.IsBlock(fn.Body()) {
		return nil
	}
	body := fn.Body()
	statements := tsx.Statements(body)
	var result *ast.Node
	if len(statements) > 0 && ast.IsReturnStatement(statements[len(statements)-1]) {
		result = strip(statements[len(statements)-1].Expression())
	}
	if result == nil || !ast.IsPropertyAccessExpression(result) || result.Name().Text() != "href" {
		return nil
	}
	if !everyReturn(body, func(expression *ast.Node) bool { return expression == result }) {
		return nil
	}
	url := strip(result.Expression())
	if !ast.IsIdentifier(url) || !everyReference(body, url, typeChecker, func(reference *ast.Node) bool { return reference == url || queryOperation(reference) }) {
		return nil
	}
	declaration := secmisc.ConstantDeclaration(url, typeChecker)
	if declaration == nil || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	input := singleUrlArgument(declaration.Initializer(), typeChecker)
	if input == nil || !ast.IsIdentifier(input) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(input)
	if symbol == nil || taintpath.IsReassigned(fn, symbol, typeChecker, true, nil) {
		return nil
	}
	return mappedInput(call, input, tsx.Parameters(fn), typeChecker)
}

func guardedParse(declaration *ast.Node, scope *ast.Node, typeChecker *checker.Checker) *ast.Node {
	writes := taint.AssignmentsTo(declaration, scope, typeChecker)
	if len(writes) == 0 || len(writes) > 1 {
		return nil
	}
	write := writes[0]
	if write.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return nil
	}
	statement := tsx.Parent(write)
	if !ast.IsExpressionStatement(statement) || !ast.IsBlock(tsx.Parent(statement)) {
		return nil
	}
	block := tsx.Parent(statement)
	attempt := tsx.Parent(block)
	if !ast.IsTryStatement(attempt) || attempt.AsTryStatement().TryBlock != block || tsx.Parent(attempt) != scope {
		return nil
	}
	if len(tsx.Statements(block)) != 1 || attempt.AsTryStatement().FinallyBlock != nil {
		return nil
	}
	catchClause := attempt.AsTryStatement().CatchClause
	if catchClause == nil {
		return nil
	}
	fallback := tsx.Statements(catchClause.AsCatchClause().Block)
	if len(fallback) != 1 || !ast.IsReturnStatement(fallback[0]) {
		return nil
	}
	if returned := strip(fallback[0].Expression()); returned != nil && returned.Kind == ast.KindFalseKeyword {
		return write
	}
	return nil
}

func originRead(reference *ast.Node) bool {
	access := tsx.Parent(reference)
	return ast.IsPropertyAccessExpression(access) &&
		tsx.Unreparse(access.Expression()) == reference &&
		originReadFields[access.Name().Text()] &&
		!ast.IsAssignmentTarget(access) &&
		!ast.IsDeleteExpression(tsx.Parent(access))
}

func originInput(node *ast.Node, scope *ast.Node, typeChecker *checker.Checker) *ast.Node {
	access := strip(node)
	if !ast.IsPropertyAccessExpression(access) || access.Name().Text() != "origin" {
		return nil
	}
	receiver := strip(access.Expression())
	if !ast.IsIdentifier(receiver) {
		return singleUrlArgument(receiver, typeChecker)
	}
	declaration := declarationOf(receiver, typeChecker)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	statement := tsx.Parent(tsx.Parent(declaration))
	if !ast.IsVariableStatement(statement) || tsx.Parent(statement) != scope {
		return nil
	}
	var write *ast.Node
	if declaration.Initializer() == nil {
		write = guardedParse(declaration, scope, typeChecker)
	}
	if !everyReference(scope, declaration.Name(), typeChecker, func(reference *ast.Node) bool {
		return (write != nil && reference == write.AsBinaryExpression().Left) || originRead(reference)
	}) {
		return nil
	}
	initializer := declaration.Initializer()
	if initializer == nil && write != nil {
		initializer = write.AsBinaryExpression().Right
	}
	return singleUrlArgument(initializer, typeChecker)
}

func defaultImportSource(receiver *ast.Node, typeChecker *checker.Checker) *ast.Node {
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(receiver); symbol != nil && len(symbol.Declarations) > 0 {
		declaration = symbol.Declarations[0]
	}
	if declaration != nil && ast.IsImportClause(declaration) && declaration.Name() != nil && ast.IsImportDeclaration(tsx.Parent(declaration)) {
		return tsx.Parent(declaration).AsImportDeclaration().ModuleSpecifier
	}
	return requiredDefaultSource(declaration, typeChecker)
}

func requiredDefaultSource(declaration *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	if !ast.IsSourceFile(tsx.Parent(tsx.Parent(tsx.Parent(declaration)))) {
		return nil
	}
	initializer := strip(declaration.Initializer())
	if initializer == nil || !ast.IsPropertyAccessExpression(initializer) || initializer.Name().Text() != "default" {
		return nil
	}
	loaded := strip(initializer.Expression())
	if !ast.IsCallExpression(loaded) || len(tsx.Arguments(loaded)) != 1 {
		return nil
	}
	callee := strip(loaded.Expression())
	if !ast.IsIdentifier(callee) || callee.Text() != "require" || !coresyntaxast.IsGlobalIdentifier(callee, typeChecker) {
		return nil
	}
	if ast.IsStringLiteralLike(argumentAt(loaded, 0)) {
		return argumentAt(loaded, 0)
	}
	return nil
}

func configuredProvider(receiver *ast.Node, getter string, typeChecker *checker.Checker) bool {
	module := defaultImportSource(receiver, typeChecker)
	var source *ast.SourceFile
	if module != nil {
		if symbol := coresyntaxast.ModuleSymbolAtLocation(module, typeChecker); symbol != nil {
			for _, declaration := range symbol.Declarations {
				if ast.IsSourceFile(declaration) {
					source = declaration.AsSourceFile()
					break
				}
			}
		}
	}
	if source == nil || source.IsDeclarationFile {
		return false
	}
	var exported *ast.Node
	for _, statement := range tsx.Statements(source.AsNode()) {
		if ast.IsExportAssignment(statement) {
			exported = statement
			break
		}
	}
	var identifier *ast.Node
	if exported != nil {
		identifier = strip(exported.Expression())
	}
	if identifier == nil || !ast.IsIdentifier(identifier) || (exported != nil && exported.AsExportAssignment().IsExportEquals) {
		return false
	}
	var created *ast.Node
	if constant := secmisc.ConstantDeclaration(identifier, typeChecker); constant != nil {
		created = strip(constant.Initializer())
	}
	if created == nil || !ast.IsNewExpression(created) || securitybindings.ImportedFrom(strip(created.Expression()), typeChecker) == nil {
		return false
	}
	options := strip(argumentAt(created, 0))
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return false
	}
	fields := map[string]bool{}
	properties := options.Properties()
	for _, property := range properties {
		text, known := secmisc.NameText(property.Name())
		if !known {
			return false
		}
		fields[text] = true
	}
	if len(fields) != len(properties) {
		return false
	}
	frozen := strip(secmisc.PropertyValue(options, "frozen"))
	callback := strip(secmisc.PropertyValue(options, getter))
	if frozen == nil || frozen.Kind != ast.KindTrueKeyword || callback == nil || !ast.IsPropertyAccessExpression(callback) {
		return false
	}
	var sourceModule string
	if binding := securitybindings.ImportedFrom(strip(callback.Expression()), typeChecker); binding != nil {
		sourceModule = binding.Module
	}
	return callback.Name().Text() == getter && sourceModule != "" && configuredSourceModule.Test(sourceModule)
}

func compareWithSite(input *ast.Node, context *model.SecurityRuleContext) (OriginProof, bool) {
	if ast.IsStringLiteralLike(input) {
		if absoluteHttpUrl.Test(input.Text()) && urlCanParse(input.Text()) {
			return OriginProofFixed, true
		}
		return "", false
	}
	if !ast.IsCallExpression(input) || len(tsx.Arguments(input)) != 0 {
		return "", false
	}
	callee := strip(input.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return "", false
	}
	receiver := strip(callee.Expression())
	if !ast.IsIdentifier(receiver) || !configuredProvider(receiver, callee.Name().Text(), context.Checker) {
		return "", false
	}
	symbol := context.Checker.GetSymbolAtLocation(receiver)
	if symbol == nil || taintpath.IsReassigned(ast.GetSourceFileOfNode(receiver).AsNode(), symbol, context.Checker, true, nil) {
		return "", false
	}
	// Without the provider's implementation, the comparison merits an origin review.
	if context.Taint.Trace(input, model.SinkKindRedirect, nil) == nil {
		return OriginProofConfigured, true
	}
	return "", false
}

func originComparison(expression *ast.Node, input *ast.Node, scope *ast.Node, context *model.SecurityRuleContext) (OriginProof, bool) {
	value := strip(expression)
	if value == nil || !ast.IsBinaryExpression(value) {
		return "", false
	}
	binary := value.AsBinaryExpression()
	if binary.OperatorToken.Kind == ast.KindAmpersandAmpersandToken {
		if proof, ok := originComparison(binary.Left, input, scope, context); ok {
			return proof, true
		}
		return originComparison(binary.Right, input, scope, context)
	}
	if binary.OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken {
		return "", false
	}
	typeChecker := context.Checker
	left := originInput(binary.Left, scope, typeChecker)
	right := originInput(binary.Right, scope, typeChecker)
	if left == nil || right == nil {
		return "", false
	}
	if declarationOf(left, typeChecker) == input {
		return compareWithSite(right, context)
	}
	if declarationOf(right, typeChecker) == input {
		return compareWithSite(left, context)
	}
	return "", false
}

func sameOriginGuard(call *ast.Node, context *model.SecurityRuleContext) (OriginProof, bool) {
	typeChecker := context.Checker
	fn := localHelper(call, typeChecker)
	if fn == nil || fn.Body() == nil || !ast.IsBlock(fn.Body()) {
		return "", false
	}
	scope := fn.Body()
	parameters := tsx.Parameters(fn)
	if len(parameters) == 0 {
		return "", false
	}
	input := parameters[0]
	parameter := input.AsParameterDeclaration()
	if !ast.IsIdentifier(input.Name()) || parameter.Initializer != nil || parameter.DotDotDotToken != nil {
		return "", false
	}
	symbol := typeChecker.GetSymbolAtLocation(input.Name())
	if symbol == nil || taintpath.IsReassigned(fn, symbol, typeChecker, true, nil) {
		return "", false
	}
	var proof OriginProof
	checked := everyReturn(scope, func(expression *ast.Node) bool {
		if expression != nil && expression.Kind == ast.KindFalseKeyword {
			return true
		}
		comparison, ok := originComparison(expression, input, scope, context)
		if !ok {
			return false
		}
		if proof == "" || comparison == OriginProofConfigured {
			proof = comparison
		}
		return true
	})
	if checked {
		return proof, proof != ""
	}
	return "", false
}

// QueryOnlyRedirect returns the origin proof when the redirect only changes the query, or ok=false (undefined in TS).
func QueryOnlyRedirect(sink *ast.Node, target *ast.Node, context *model.SecurityRuleContext) (proof OriginProof, ok bool) {
	typeChecker := context.Checker
	input := formattedInput(target, typeChecker)
	if input == nil || !ast.IsIdentifier(input) {
		return "", false
	}
	binding := declarationOf(input, typeChecker)
	if binding == nil || !ast.IsVariableDeclaration(binding) {
		return "", false
	}
	name := binding.Name()
	if !ast.IsIdentifier(name) {
		return "", false
	}
	if binding.Parent.Flags&ast.NodeFlagsConst == 0 {
		return "", false
	}
	initializer := strip(binding.Initializer())
	if initializer == nil {
		return "", false
	}
	stringInput := typeChecker.GetTypeAtLocation(initializer).Flags()&checker.TypeFlagsStringLike != 0
	requestField := false
	if ast.IsPropertyAccessExpression(initializer) || ast.IsElementAccessExpression(initializer) {
		if trace := context.Taint.Trace(initializer, model.SinkKindRedirect, nil); trace != nil {
			requestField = trace.SourceKind == "request"
		}
	}
	if !stringInput && !requestField {
		return "", false
	}
	fixedInput := stringInput || typeChecker.GetTypeAtLocation(name).Flags()&checker.TypeFlagsStringLike != 0
	type comparisonResult struct {
		proof OriginProof
		ok    bool
	}
	comparisons := map[*ast.Node]comparisonResult{}
	proves := func(fixedOnly bool) bool {
		return taintpath.IsGuardedByCondition(sink, func(condition *ast.Node, truth bool) bool {
			if !truth || !ast.IsCallExpression(condition) {
				return false
			}
			for _, conditionArgument := range tsx.Arguments(condition) {
				if ast.IsSpreadElement(conditionArgument) {
					return false
				}
			}
			argument := strip(argumentAt(condition, 0))
			if argument == nil || declarationOf(argument, typeChecker) != binding {
				return false
			}
			if _, known := comparisons[condition]; !known {
				stable := everyReference(secmisc.ScopeOf(sink), name, typeChecker, func(reference *ast.Node) bool {
					return reference == input || reference == argument
				})
				var computed comparisonResult
				if stable {
					computed.proof, computed.ok = sameOriginGuard(condition, context)
				}
				comparisons[condition] = computed
			}
			comparison := comparisons[condition]
			return (fixedInput && comparison.ok && comparison.proof == OriginProofFixed) ||
				(!fixedOnly && comparison.ok && comparison.proof == OriginProofConfigured)
		})
	}
	if proves(true) {
		return OriginProofFixed, true
	}
	if proves(false) {
		return OriginProofConfigured, true
	}
	return "", false
}

// urlCanParse is `URL.canParse(text)` for text that starts with `http://` or `https://`: the WHATWG parser's
// authority, port, IPv6 and IPv4 rules. Deviation: a non-ASCII host is accepted without running IDNA, and punycode
// labels are only checked for being non-empty.
func urlCanParse(text string) bool {
	input := strings.TrimFunc(text, func(character rune) bool { return character <= 0x20 })
	input = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(input)
	colon := strings.Index(input, ":")
	if colon < 0 {
		return false
	}
	scheme := strings.ToLower(input[:colon])
	if scheme != "http" && scheme != "https" {
		return false
	}
	rest := strings.TrimLeft(input[colon+1:], "/\\")
	authority := rest
	if end := strings.IndexAny(rest, "/\\?#"); end >= 0 {
		authority = rest[:end]
	}
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		authority = authority[at+1:]
		if authority == "" {
			return false
		}
	}
	host, port, hasPort := splitAuthority(authority)
	if host == "" {
		return false
	}
	if hasPort && !validUrlPort(port) {
		return false
	}
	return validUrlHost(host)
}

// splitAuthority ends the host at the first colon outside square brackets.
func splitAuthority(authority string) (host string, port string, hasPort bool) {
	insideBrackets := false
	for index := 0; index < len(authority); index++ {
		switch authority[index] {
		case '[':
			insideBrackets = true
		case ']':
			insideBrackets = false
		case ':':
			if !insideBrackets {
				return authority[:index], authority[index+1:], true
			}
		}
	}
	return authority, "", false
}

func validUrlPort(port string) bool {
	for index := 0; index < len(port); index++ {
		if port[index] < '0' || port[index] > '9' {
			return false
		}
	}
	digits := strings.TrimLeft(port, "0")
	if len(digits) > 5 {
		return false
	}
	if digits == "" {
		return true
	}
	number, err := strconv.Atoi(digits)
	return err == nil && number <= 65535
}

func validUrlHost(host string) bool {
	if strings.HasPrefix(host, "[") {
		if !strings.HasSuffix(host, "]") || strings.Contains(host, "%") {
			return false
		}
		address, err := netip.ParseAddr(host[1 : len(host)-1])
		return err == nil && address.Is6()
	}
	decoded, err := neturl.PathUnescape(host)
	if err != nil {
		decoded = host
	}
	if !utf8.ValidString(decoded) {
		return false
	}
	domain := strings.ToLower(decoded)
	if domain == "" || strings.ContainsFunc(domain, isForbiddenDomainCodePoint) {
		return false
	}
	for _, label := range strings.Split(domain, ".") {
		if label == "xn--" {
			return false
		}
	}
	if !endsInANumber(domain) {
		return true
	}
	return parsesAsIpv4(domain)
}

func isForbiddenDomainCodePoint(character rune) bool {
	return character <= 0x20 || character == 0x7f || strings.ContainsRune("#%/:<>?@[\\]^|", character)
}

// parseIpv4Number is the WHATWG IPv4 number parser; ok is false on a failure or a value beyond 64 bits.
func parseIpv4Number(part string) (value uint64, ok bool) {
	if part == "" {
		return 0, false
	}
	radix := 10
	if len(part) >= 2 && (strings.HasPrefix(part, "0x") || strings.HasPrefix(part, "0X")) {
		part = part[2:]
		radix = 16
	} else if len(part) >= 2 && part[0] == '0' {
		part = part[1:]
		radix = 8
	}
	if part == "" {
		return 0, true
	}
	parsed, err := strconv.ParseUint(part, radix, 64)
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
	_, ok := parseIpv4Number(last)
	return ok && (strings.HasPrefix(last, "0x") || strings.HasPrefix(last, "0X"))
}

func parsesAsIpv4(host string) bool {
	parts := strings.Split(host, ".")
	if parts[len(parts)-1] == "" && len(parts) > 1 {
		parts = parts[:len(parts)-1]
	}
	if len(parts) > 4 {
		return false
	}
	numbers := make([]uint64, 0, len(parts))
	for _, part := range parts {
		number, ok := parseIpv4Number(part)
		if !ok {
			return false
		}
		numbers = append(numbers, number)
	}
	for _, number := range numbers[:len(numbers)-1] {
		if number > 255 {
			return false
		}
	}
	limit := uint64(1) << (8 * uint(5-len(numbers)))
	return numbers[len(numbers)-1] < limit
}
