package exposureprototype

import (
	"math"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var lifetimeName = jsre.MustCompile(`(?:ttl|max_?age|_age|expiry|expires_?in)$`, "i")
var identifierSuffix = jsre.MustCompile(`id$`, "i")
var downloadPurpose = jsre.MustCompile(`(?:^|[-_])(download|export|attachment)(?:$|[-_])`, "i")

// soleUse returns the only use of name below body, nil where the TS returns undefined.
func soleUse(name *ast.Node, body *ast.Node, typeChecker *checker.Checker) *ast.Node {
	var uses []*ast.Node
	for _, reference := range coresyntaxast.ReferencesOf(name, body, typeChecker) {
		parent := tsx.Parent(reference)
		if ast.IsPrefixUnaryExpression(parent) && parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken &&
			ast.IsIfStatement(tsx.Parent(parent)) {
			continue
		}
		uses = append(uses, reference)
	}
	if len(uses) == 1 {
		return uses[0]
	}
	return nil
}

// Follow only direct, unambiguous argument bindings. Forwarding the token for
// another use as well could make it a general credential.
func forwardedUse(use *ast.Node, typeChecker *checker.Checker) *ast.Node {
	var object *ast.Node
	if ast.IsShorthandPropertyAssignment(tsx.Parent(use)) {
		object = tsx.Parent(tsx.Parent(use))
	}
	argument := use
	if object != nil {
		argument = object
	}
	call := tsx.Parent(argument)
	if !ast.IsCallExpression(call) {
		return nil
	}
	arguments := astkit.Arguments(call)
	argumentIndex := -1
	for index, candidate := range arguments {
		if ast.IsSpreadElement(candidate) {
			return nil
		}
		if argumentIndex < 0 && candidate == argument {
			argumentIndex = index
		}
	}
	signature := typeChecker.GetResolvedSignature(call)
	var method *ast.Node
	if signature != nil {
		method = signature.Declaration()
	}
	if method == nil || !ast.IsMethodDeclaration(method) || method.Body() == nil {
		return nil
	}
	parameters := tsx.Parameters(method)
	if argumentIndex < 0 || argumentIndex >= len(parameters) {
		return nil
	}
	parameter := parameters[argumentIndex].Name()
	if parameter == nil {
		return nil
	}
	if object == nil {
		if ast.IsIdentifier(parameter) {
			return soleUse(parameter, method.Body(), typeChecker)
		}
		return nil
	}
	if !ast.IsObjectBindingPattern(parameter) {
		return nil
	}
	for _, property := range object.Properties() {
		if ast.IsSpreadAssignment(property) {
			return nil
		}
	}
	for _, binding := range parameter.Elements() {
		name := binding.Name()
		if binding.AsBindingElement().PropertyName == nil && name != nil && ast.IsIdentifier(name) && name.Text() == use.Text() {
			return soleUse(name, method.Body(), typeChecker)
		}
	}
	return nil
}

type linkResult struct {
	name      *ast.Node
	condition *ast.Node
}

// resultOf returns nil where the TS returns undefined; scope is 'route' or 'verifier'.
func resultOf(call *ast.Node, scope string) *linkResult {
	value := call
	if ast.IsAwaitExpression(tsx.Parent(call)) {
		value = tsx.Parent(call)
	}
	result := tsx.Parent(value)
	if !ast.IsVariableDeclaration(result) || !ast.IsIdentifier(result.Name()) || !coresyntaxast.IsConstDeclaration(result) {
		return nil
	}
	statement := tsx.Parent(tsx.Parent(result))
	if !ast.IsVariableStatement(statement) || !ast.IsBlock(tsx.Parent(statement)) {
		return nil
	}
	siblings := tsx.Statements(tsx.Parent(statement))
	var next *ast.Node
	for index, sibling := range siblings {
		if sibling == statement && index+1 < len(siblings) {
			next = siblings[index+1]
		}
	}
	if next == nil || !ast.IsIfStatement(next) {
		return nil
	}
	thenStatement := next.AsIfStatement().ThenStatement
	exit := thenStatement
	if ast.IsBlock(thenStatement) {
		exit = nil
		if statements := tsx.Statements(thenStatement); len(statements) > 0 {
			exit = statements[len(statements)-1]
		}
	}
	if exit == nil || (!ast.IsThrowStatement(exit) && !(scope == "route" && ast.IsReturnStatement(exit) && exit.Expression() == nil)) {
		return nil
	}
	return &linkResult{name: result.Name(), condition: next.Expression()}
}

func rejectsMismatch(condition *ast.Node, name *ast.Node, typeChecker *checker.Checker, matches func(field string, expected *ast.Node) bool) bool {
	if !ast.IsBinaryExpression(condition) {
		return false
	}
	binary := condition.AsBinaryExpression()
	if binary.OperatorToken.Kind == ast.KindBarBarToken {
		return rejectsMismatch(binary.Left, name, typeChecker, matches) ||
			rejectsMismatch(binary.Right, name, typeChecker, matches)
	}
	left, right := tsx.Unreparse(binary.Left), tsx.Unreparse(binary.Right)
	if binary.OperatorToken.Kind != ast.KindExclamationEqualsEqualsToken || !ast.IsPropertyAccessExpression(left) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(tsx.Unreparse(left.Expression()))
	return symbol != nil && symbol.ValueDeclaration == tsx.Parent(name) && matches(left.Name().Text(), right)
}

// factoryKeyWrite reports whether node is a `set` on the cache under a key the factory builds, and returns its expiry
// argument.
func factoryKeyWrite(node *ast.Node, cache *ast.Symbol, factory *ast.Node, typeChecker *checker.Checker) (ttl *ast.Node, writes bool) {
	if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(tsx.Unreparse(node.Expression())) {
		return nil, false
	}
	name, ok := secexposure.MethodName(node)
	if !ok || name != "set" ||
		typeChecker.GetSymbolAtLocation(tsx.Unreparse(tsx.Unreparse(node.Expression()).Expression())) != cache {
		return nil, false
	}
	arguments := astkit.Arguments(node)
	var written *ast.Node
	if len(arguments) > 0 {
		written = arguments[0]
	}
	if len(arguments) > 2 {
		ttl = arguments[2]
	}
	if written == nil || !ast.IsCallExpression(written) {
		return nil, false
	}
	signature := typeChecker.GetResolvedSignature(written)
	if signature == nil || signature.Declaration() != factory {
		return nil, false
	}
	return ttl, true
}

// A redirect token indexes a server-side record. Require the same cache
// and key factory on issuance, with an explicit expiry on the write.
func expiringLookup(call *ast.Node, typeChecker *checker.Checker) bool {
	signature := typeChecker.GetResolvedSignature(call)
	var reader *ast.Node
	if signature != nil {
		reader = signature.Declaration()
	}
	if reader == nil || !ast.IsMethodDeclaration(reader) || reader.Body() == nil || len(tsx.Statements(reader.Body())) != 1 {
		return false
	}
	statement := tsx.Statements(reader.Body())[0]
	if !ast.IsReturnStatement(statement) {
		return false
	}
	get := secexposure.UnwrapAwaited(tsx.Unreparse(statement.Expression()))
	if get == nil || !ast.IsCallExpression(get) || !ast.IsPropertyAccessExpression(tsx.Unreparse(get.Expression())) {
		return false
	}
	if name, ok := secexposure.MethodName(get); !ok || name != "get" {
		return false
	}
	key := astkit.Argument(get, 0)
	readerParameters := tsx.Parameters(reader)
	if key == nil || !ast.IsCallExpression(key) || astkit.Argument(key, 0) == nil || len(readerParameters) == 0 {
		return false
	}
	keyed := typeChecker.GetSymbolAtLocation(astkit.Argument(key, 0))
	if keyed == nil || keyed.ValueDeclaration != readerParameters[0] {
		return false
	}
	cache := typeChecker.GetSymbolAtLocation(tsx.Unreparse(tsx.Unreparse(get.Expression()).Expression()))
	var factory *ast.Node
	if keySignature := typeChecker.GetResolvedSignature(key); keySignature != nil {
		factory = keySignature.Declaration()
	}
	if cache == nil || factory == nil || !ast.IsClassDeclaration(tsx.Parent(reader)) {
		return false
	}
	found := false
	var missingLifetime func(node *ast.Node) bool
	missingLifetime = func(node *ast.Node) bool {
		if ttl, writes := factoryKeyWrite(node, cache, factory, typeChecker); writes {
			found = true
			if !hasLifetime(node, ttl, typeChecker) {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, missingLifetime)
	}
	return !missingLifetime(tsx.Parent(reader)) && found
}

func positiveLifetime(expression *ast.Node, typeChecker *checker.Checker) bool {
	value := secexposure.ResolveConstant(expression, typeChecker, 0)
	if ast.IsNumericLiteral(value) {
		number, ok := jskit.ToNumber(value.Text())
		return ok && !math.IsInf(number, 0) && number > 0
	}
	if !ast.IsIdentifier(value) || !lifetimeName.Test(value.Text()) {
		return false
	}
	return isImportedName(value, typeChecker)
}

// isImportedName is `!!checker.getSymbolAtLocation(name)?.declarations?.some(ts.isImportSpecifier)`.
func isImportedName(name *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if ast.IsImportSpecifier(declaration) {
			return true
		}
	}
	return false
}

func hasLifetime(set *ast.Node, ttl *ast.Node, typeChecker *checker.Checker) bool {
	if ttl == nil {
		return false
	}
	// A resolved two-argument Map.set ignores a third value. For packages
	// without declarations, require an explicit imported lifetime instead.
	var signature *ast.Node
	if resolved := typeChecker.GetResolvedSignature(set); resolved != nil {
		signature = resolved.Declaration()
	}
	if signature != nil {
		if !ast.IsMethodDeclaration(signature) && !ast.IsMethodSignatureDeclaration(signature) {
			return false
		}
		parameters := tsx.Parameters(signature)
		if len(parameters) < 3 {
			return false
		}
		parameter := parameters[2].Name()
		if parameter == nil || !ast.IsIdentifier(parameter) || !lifetimeName.Test(parameter.Text()) {
			return false
		}
		value := secexposure.ResolveConstant(ttl, typeChecker, 0)
		if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindAsteriskToken {
			binary := value.AsBinaryExpression()
			return positiveLifetime(binary.Left, typeChecker) && positiveLifetime(binary.Right, typeChecker)
		}
		return positiveLifetime(value, typeChecker)
	}
	return ast.IsIdentifier(ttl) && lifetimeName.Test(ttl.Text()) && isImportedName(ttl, typeChecker)
}

func scopedRedirect(use *ast.Node, request *ast.Node, typeChecker *checker.Checker) bool {
	call := tsx.Parent(use)
	if !ast.IsCallExpression(call) {
		return false
	}
	arguments := astkit.Arguments(call)
	if len(arguments) == 0 || arguments[0] != use || len(arguments) != 1 {
		return false
	}
	result := resultOf(call, "route")
	return result != nil &&
		rejectsMismatch(result.condition, result.name, typeChecker, func(field string, expected *ast.Node) bool {
			if !identifierSuffix.Test(field) || !ast.IsPropertyAccessExpression(expected) {
				return false
			}
			params := tsx.Unreparse(expected.Expression())
			return ast.IsPropertyAccessExpression(params) && params.Name().Text() == "params" &&
				typeChecker.GetSymbolAtLocation(tsx.Unreparse(params.Expression())) == typeChecker.GetSymbolAtLocation(request)
		}) &&
		expiringLookup(call, typeChecker)
}

func jwtVerification(call *ast.Node, typeChecker *checker.Checker) bool {
	arguments := astkit.Arguments(call)
	if len(arguments) < 2 {
		return false
	}
	for _, argument := range arguments {
		if ast.IsSpreadElement(argument) {
			return false
		}
	}
	callee := tsx.Unreparse(call.Expression())
	if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "verify" {
		source := securitybindings.ImportedFrom(tsx.Unreparse(callee.Expression()), typeChecker)
		return source != nil && source.Module == "jsonwebtoken" && source.Exported != nil && (*source.Exported == "*" || *source.Exported == "default")
	}
	source := securitybindings.ImportedFrom(callee, typeChecker)
	return source != nil && source.Module == "jsonwebtoken" && source.Exported != nil && *source.Exported == "verify"
}

// A wrapper may choose different signing keys, but every return path must
// supply claims verified from the same token, including fallback paths.
func returnsVerifiedClaims(call *ast.Node, typeChecker *checker.Checker) bool {
	if jwtVerification(call, typeChecker) {
		return true
	}
	var target *ast.Node
	if signature := typeChecker.GetResolvedSignature(call); signature != nil {
		target = signature.Declaration()
	}
	if !queryloopsguard.IsProjectFunction(target) {
		return false
	}
	parameters := tsx.Parameters(target)
	if len(parameters) == 0 {
		return false
	}
	token := parameters[0]
	if !ast.IsIdentifier(token.Name()) || token.AsParameterDeclaration().DotDotDotToken != nil || token.Initializer() != nil {
		return false
	}
	for _, use := range coresyntaxast.ReferencesOf(token.Name(), target.Body(), typeChecker) {
		if ast.IsAssignmentTarget(use) {
			return false
		}
	}
	returns := queryloopsguard.ReturnStatements(target)
	if len(returns) == 0 {
		return false
	}
	for _, returned := range returns {
		value := secexposure.UnwrapAwaited(tsx.Unreparse(returned.Expression()))
		if value != nil && ast.IsIdentifier(value) {
			var binding *ast.Node
			if symbol := typeChecker.GetSymbolAtLocation(value); symbol != nil {
				binding = symbol.ValueDeclaration
			}
			if binding == nil || !ast.IsVariableDeclaration(binding) || !ast.IsIdentifier(binding.Name()) {
				return false
			}
			reads := coresyntaxast.ReferencesOf(binding.Name(), target.Body(), typeChecker)
			if len(reads) != 1 || reads[0] != value {
				return false
			}
		}
		verification := value
		if value != nil && ast.IsIdentifier(value) {
			verification = sharedmisc.ConstInitializer(value, typeChecker)
		}
		if verification == nil || !ast.IsCallExpression(verification) || !jwtVerification(verification, typeChecker) {
			return false
		}
		verified := typeChecker.GetSymbolAtLocation(astkit.Argument(verification, 0))
		if verified == nil || verified.ValueDeclaration != token {
			return false
		}
	}
	return true
}

func scopedDownload(use *ast.Node, typeChecker *checker.Checker) bool {
	service := forwardedUse(use, typeChecker)
	var verifier *ast.Node
	if service != nil {
		verifier = forwardedUse(service, typeChecker)
	}
	var call *ast.Node
	if verifier != nil {
		call = tsx.Parent(verifier)
	}
	if call == nil || !ast.IsCallExpression(call) || astkit.Argument(call, 0) != verifier || !returnsVerifiedClaims(call, typeChecker) {
		return false
	}
	result := resultOf(call, "verifier")
	if result == nil {
		return false
	}
	verifierMethod := tsx.FindAncestor(call, ast.IsMethodDeclaration)
	if verifierMethod == nil {
		return false
	}
	return rejectsMismatch(result.condition, result.name, typeChecker, func(field string, expected *ast.Node) bool {
		if !identifierSuffix.Test(field) || !ast.IsIdentifier(expected) {
			return false
		}
		symbol := typeChecker.GetSymbolAtLocation(expected)
		if symbol == nil {
			return false
		}
		for _, parameter := range tsx.Parameters(verifierMethod) {
			if parameter == symbol.ValueDeclaration {
				return true
			}
		}
		return false
	}) &&
		rejectsMismatch(result.condition, result.name, typeChecker, func(field string, expected *ast.Node) bool {
			return field == "purpose" && ast.IsStringLiteralLike(expected) && downloadPurpose.Test(expected.Text())
		})
}

// hasScopedLinkToken takes an action of 'redirect' or 'download'.
func hasScopedLinkToken(node *ast.Node, body *ast.Node, action string, typeChecker *checker.Checker) bool {
	nodeParent := tsx.Parent(node)
	if action == "download" && ast.IsDecorator(nodeParent) && ast.IsParameterDeclaration(tsx.Parent(nodeParent)) {
		name := tsx.Parent(nodeParent).Name()
		if !ast.IsIdentifier(name) {
			return false
		}
		use := soleUse(name, body, typeChecker)
		return use != nil && scopedDownload(use, typeChecker)
	}
	if action != "redirect" || !ast.IsPropertyAccessExpression(node) || !ast.IsPropertyAccessExpression(tsx.Unreparse(node.Expression())) ||
		!ast.IsIdentifier(tsx.Unreparse(tsx.Unreparse(node.Expression()).Expression())) {
		return false
	}
	inner := tsx.Unreparse(node.Expression())
	// Both reads in a typeof guard refer to the same query member.
	parent := nodeParent
	if ast.IsTypeOfExpression(nodeParent) {
		parent = tsx.Parent(tsx.Parent(nodeParent))
	}
	if !ast.IsConditionalExpression(parent) {
		return false
	}
	conditional := parent.AsConditionalExpression()
	if !ast.IsBinaryExpression(conditional.Condition) {
		return false
	}
	condition := conditional.Condition.AsBinaryExpression()
	conditionRight, conditionLeft := tsx.Unreparse(condition.Right), tsx.Unreparse(condition.Left)
	if condition.OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken || !ast.IsStringLiteral(conditionRight) ||
		conditionRight.Text() != "string" || !ast.IsTypeOfExpression(conditionLeft) ||
		nodeText(tsx.Unreparse(conditionLeft.Expression())) != nodeText(node) ||
		nodeText(tsx.Unreparse(conditional.WhenTrue)) != nodeText(node) ||
		!ast.IsIdentifier(tsx.Unreparse(conditional.WhenFalse)) || tsx.Unreparse(conditional.WhenFalse).Text() != "undefined" {
		return false
	}
	declaration := tsx.Parent(parent)
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) || !coresyntaxast.IsConstDeclaration(declaration) {
		return false
	}
	use := soleUse(declaration.Name(), body, typeChecker)
	return use != nil && scopedRedirect(use, tsx.Unreparse(inner.Expression()), typeChecker)
}
