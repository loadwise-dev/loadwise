package coreuncaught

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/rel"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource2"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const jsonCastRuleID = "unchecked-json-cast"

var (
	typescriptFile = jsre.MustCompile(`\.[cm]?tsx?$`, "i")
	requestName    = jsre.MustCompile(`^req(?:uest)?$`, "")
	// Methods that check a value against a schema: zod, valibot, yup, joi, superstruct, io-ts, typia, ajv, TypeBox.
	validatingMethods = map[string]bool{
		"parse": true, "parseAsync": true, "safeParse": true, "safeParseAsync": true, "validate": true,
		"validateSync": true, "validateAsync": true, "assert": true, "assertEquals": true, "is": true,
		"check": true, "Check": true, "decode": true, "cast": true,
	}
	// class-validator and class-transformer functions, plus named guards such as isUser(value) or parseUser(value).
	validatingFunctions    = map[string]bool{"validate": true, "validateSync": true, "validateOrReject": true, "plainToInstance": true, "plainToClass": true}
	validatingFunctionName = jsre.MustCompile(`^(?:is|assert|validate|parse|ensure)[A-Z]`, "")
	// celebrate and express-validator middleware passed next to a route handler.
	routeValidators        = map[string]bool{"celebrate": true, "checkSchema": true, "body": true}
	builtinGlobalReceivers = map[string]bool{"JSON": true, "Number": true, "Date": true, "Object": true, "Array": true, "Reflect": true, "Math": true, "String": true}
	jsonSourcePattern      = jsre.MustCompile(`\b(?:JSON|json|body)\b`, "")
)

func hasJSONSource(text string) bool {
	// Match candidate tokens only. Brackets, comments and whitespace between
	// them are resolved by the syntax checks below.
	return (strings.Contains(text, "JSON") || strings.Contains(text, "json") || strings.Contains(text, "body")) &&
		jsonSourcePattern.Test(text)
}

const (
	localReason   = "The value comes from parsed text or a response body, not directly from a request; check whether its source is trusted."
	genericReason = "The cast is to a type parameter, so the caller chooses the type and owns the check."
	// Any caller chooses the request body, and a field of it reaching a string method fails as soon as
	// the caller sends another type there.
	requestBodyConfidenceReason = "The cast value is the request body, which any caller chooses, and one of its fields reaches a string method with no type check first."
)

type jsonSource string

const (
	requestBody  jsonSource = "request body"
	parsedJSON   jsonSource = "parsed JSON"
	responseBody jsonSource = "response body"
)

func skipOuter(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(tsx.Unreparse(node), ast.OEKAll)
}

func isJsonCall(call *ast.Node, method string, typeChecker *checker.Checker) bool {
	member, ok := coresyntaxast.MemberAccess(skipOuter(call.Expression()))
	if !ok || member.Name != method {
		return false
	}
	receiver := skipOuter(member.Receiver)
	if typeChecker == nil {
		return ast.IsIdentifier(receiver) && receiver.Text() == "JSON"
	}
	return coresyntaxast.IsUnshadowedGlobal(receiver, "JSON", typeChecker)
}

// The receiver of a body read such as response.json().
func jsonBodyReceiver(node *ast.Node) *ast.Node {
	if !ast.IsCallExpression(node) || len(tsx.Arguments(node)) > 0 {
		return nil
	}
	if member, ok := coresyntaxast.MemberAccess(skipOuter(node.Expression())); ok && member.Name == "json" {
		return member.Receiver
	}
	return nil
}

// A handler receives its request as a parameter; a local req is usually a fetch response.
func isParameterName(identifier *ast.Node) bool {
	for ancestor := tsx.Parent(identifier); ancestor != nil; ancestor = tsx.Parent(ancestor) {
		if !ast.IsFunctionLike(ancestor) {
			continue
		}
		for _, parameter := range tsx.Parameters(ancestor) {
			if coreresource2.BindsName(parameter.Name(), identifier.Text()) {
				return true
			}
		}
	}
	return false
}

func isRequestReceiver(node *ast.Node) bool {
	receiver := skipOuter(node)
	if ast.IsIdentifier(receiver) {
		return requestName.Test(receiver.Text()) && isParameterName(receiver)
	}
	// Koa keeps the request one level down: ctx.request.body.
	member, ok := coresyntaxast.StaticMemberName(receiver)
	return ok && member == "request"
}

// req.body, ctx.request.body, and a Lambda event.body string.
func isRequestBody(node *ast.Node) bool {
	body := skipOuter(node)
	if member, ok := coresyntaxast.StaticMemberName(body); !ok || member != "body" {
		return false
	}
	receiver := skipOuter(body.Expression())
	return isRequestReceiver(receiver) || (ast.IsIdentifier(receiver) && receiver.Text() == "event" && isParameterName(receiver))
}

func jsonSourceOf(expression, target *ast.Node, typeChecker *checker.Checker) (source jsonSource, fromRequest bool) {
	value := skipOuter(expression)
	if ast.IsCallExpression(value) && isJsonCall(value, "parse", typeChecker) {
		arguments := tsx.Arguments(value)
		if len(arguments) == 0 {
			return parsedJSON, false
		}
		text := skipOuter(arguments[0])
		// JSON.parse(JSON.stringify(value)) clones a value the program already typed.
		if ast.IsCallExpression(text) && isJsonCall(text, "stringify", typeChecker) {
			return "", false
		}
		return parsedJSON, isRequestBody(text)
	}
	if isRequestBody(value) {
		return requestBody, true
	}
	bodyCall := value
	if ast.IsAwaitExpression(value) {
		bodyCall = skipOuter(value.Expression())
	} else if !ast.IsTypeReferenceNode(target) || !ast.IsIdentifier(target.AsTypeReferenceNode().TypeName) || target.AsTypeReferenceNode().TypeName.Text() != "Promise" {
		return "", false
	}
	receiver := jsonBodyReceiver(bodyCall)
	if receiver == nil {
		return "", false
	}
	if isRequestReceiver(receiver) {
		return requestBody, true
	}
	return responseBody, false
}

func isUntypedValue(target *ast.Node) bool {
	return target.Kind == ast.KindUnknownKeyword || target.Kind == ast.KindAnyKeyword
}

func isUnknownRecord(target *ast.Node) bool {
	if ast.IsArrayTypeNode(target) {
		return isUntypedValue(target.AsArrayTypeNode().ElementType)
	}
	if !ast.IsTypeReferenceNode(target) || !ast.IsIdentifier(target.AsTypeReferenceNode().TypeName) {
		return false
	}
	name := target.AsTypeReferenceNode().TypeName.Text()
	values := target.TypeArguments()
	if name == "Promise" && len(values) == 1 {
		return claimsNothing(values[0])
	}
	// Partial<T> announces that every field is checked before use.
	if name == "Partial" {
		return true
	}
	return name == "Record" && len(values) == 2 && isUntypedValue(values[1])
}

// Targets that claim nothing beyond what the parser already guarantees.
func claimsNothing(target *ast.Node) bool {
	if ast.IsParenthesizedTypeNode(target) {
		target = target.Type()
	}
	if ast.IsUnionTypeNode(target) {
		for _, member := range target.AsUnionTypeNode().Types.Nodes {
			if !isNullish(member) && !claimsNothing(member) {
				return false
			}
		}
		return true
	}
	// { id?: unknown } names fields without claiming their types.
	if ast.IsTypeLiteralNode(target) {
		for _, member := range target.Members() {
			if member.Kind != ast.KindPropertySignature || member.Type() == nil || member.Type().Kind != ast.KindUnknownKeyword {
				return false
			}
		}
		return true
	}
	switch target.Kind {
	case ast.KindUnknownKeyword, ast.KindAnyKeyword, ast.KindStringKeyword, ast.KindNumberKeyword, ast.KindBooleanKeyword, ast.KindObjectKeyword:
		return true
	}
	return isUnknownRecord(target)
}

func isNullish(target *ast.Node) bool {
	return target.Kind == ast.KindUndefinedKeyword || (ast.IsLiteralTypeNode(target) && target.AsLiteralTypeNode().Literal.Kind == ast.KindNullKeyword)
}

func isTypeParameterTarget(target, at *ast.Node) bool {
	if !ast.IsTypeReferenceNode(target) || !ast.IsIdentifier(target.AsTypeReferenceNode().TypeName) {
		return false
	}
	name := target.AsTypeReferenceNode().TypeName.Text()
	for ancestor := tsx.Parent(at); ancestor != nil; ancestor = tsx.Parent(ancestor) {
		if !ast.IsFunctionLike(ancestor) && !ast.IsClassLike(ancestor) {
			continue
		}
		for _, parameter := range tsx.WithoutReparsed(ancestor.TypeParameters()) {
			if parameter.Name().Text() == name {
				return true
			}
		}
	}
	return false
}

// For const { posix } = require('node:path') the checker gives the binding element, while
// the syntax-only lookup gives the variable declaration that holds the require call.
func requiredSpecifier(binding *ast.Node) string {
	declaration := binding
	if ast.IsBindingElement(binding) {
		declaration = tsx.Parent(tsx.Parent(binding))
	}
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return ""
	}
	call := skipOuter(declaration.Initializer())
	if !ast.IsCallExpression(call) {
		return ""
	}
	callee := tsx.Unreparse(call.Expression())
	arguments := tsx.Arguments(call)
	if !ast.IsIdentifier(callee) || callee.Text() != "require" || len(arguments) == 0 {
		return ""
	}
	specifier := tsx.Unreparse(arguments[0])
	if ast.IsStringLiteralLike(specifier) {
		return specifier.Text()
	}
	return ""
}

func isBuiltinImport(declaration *ast.Node) bool {
	moduleName := ""
	if ast.IsImportDeclaration(declaration) && ast.IsStringLiteral(declaration.AsImportDeclaration().ModuleSpecifier) {
		moduleName = declaration.AsImportDeclaration().ModuleSpecifier.Text()
	} else {
		moduleName = requiredSpecifier(declaration)
	}
	// node:module.isBuiltin on the baseline Node runtime. Some built-ins require the prefix.
	switch moduleName {
	case "node:ffi", "node:sea", "node:sqlite", "node:test", "node:test/reporters":
		return true
	}
	switch strings.TrimPrefix(moduleName, "node:") {
	case "_http_agent", "_http_client", "_http_common", "_http_incoming", "_http_outgoing", "_http_server", "_tls_common", "_tls_wrap",
		"assert", "assert/strict", "async_hooks", "buffer", "child_process", "cluster", "console", "constants", "crypto", "dgram",
		"diagnostics_channel", "dns", "dns/promises", "domain", "events", "fs", "fs/promises", "http", "http2", "https", "inspector",
		"inspector/promises", "module", "net", "os", "path", "path/posix", "path/win32", "perf_hooks", "process", "punycode",
		"querystring", "readline", "readline/promises", "repl", "stream", "stream/consumers", "stream/promises", "stream/web",
		"string_decoder", "sys", "timers", "timers/promises", "tls", "trace_events", "tty", "url", "util", "util/types", "v8", "vm",
		"wasi", "worker_threads", "zlib":
		return true
	}
	return false
}

// A JavaScript global such as Date or Object, or a Node built-in module such as path: Date.parse, Object.is
// and path.parse read or compare a value without checking its shape.
func isBuiltinReceiver(receiver *ast.Node, typeChecker *checker.Checker, aliasDepth int) bool {
	if member, ok := coresyntaxast.MemberAccess(receiver); ok {
		owner := skipOuter(member.Receiver)
		return ast.IsIdentifier(owner) && owner.Text() == "globalThis" && builtinGlobalReceivers[member.Name] && coreresource2.BindingOf(owner, typeChecker) == nil
	}
	if !ast.IsIdentifier(receiver) {
		return false
	}
	declaration := coreresource2.BindingOf(receiver, typeChecker)
	if declaration == nil {
		return builtinGlobalReceivers[receiver.Text()]
	}
	if isBuiltinImport(declaration) {
		return true
	}
	if aliasDepth >= coreresource.MAX_ALIAS_DEPTH {
		return false
	}
	initializer := coreresource.ConstInitializerOf(declaration)
	return initializer != nil && isBuiltinReceiver(skipOuter(initializer), typeChecker, aliasDepth+1)
}

func IsValidatingCall(call *ast.Node, checker *checker.Checker) bool {
	callee := skipOuter(call.Expression())
	if ast.IsPropertyAccessExpression(callee) {
		receiver := skipOuter(callee.Expression())
		if ast.IsIdentifier(receiver) && receiver.Text() == "JSON" {
			return false
		}
		// The name test comes first: resolving the receiver walks the enclosing function, too slow for every call.
		if !validatingMethods[callee.Name().Text()] {
			return false
		}
		return !isBuiltinReceiver(receiver, checker, 0)
	}
	if !ast.IsIdentifier(callee) || callee.Text() == "parseInt" || callee.Text() == "parseFloat" {
		return false
	}
	if !validatingFunctions[callee.Text()] && !validatingFunctionName.Test(callee.Text()) {
		return false
	}
	if declaration := coreresource2.BindingOf(callee, checker); declaration != nil {
		return !isBuiltinImport(declaration)
	}
	// Global functions whose names look like guards but only test a number.
	return callee.Text() != "isNaN" && callee.Text() != "isFinite"
}

func validationArguments(scope *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	var inputs []*ast.Node
	relmisc.WalkNodes(scope, func(node *ast.Node) bool {
		if ast.IsCallExpression(node) && IsValidatingCall(node, typeChecker) {
			for _, argument := range tsx.Arguments(node) {
				inputs = append(inputs, skipOuter(argument))
			}
		}
		return false
	}, func(node *ast.Node) bool { return node != scope && ast.IsFunctionLike(node) })
	return inputs
}

// Repeated reads of req.body can name the same input. Separate parse calls produce distinct objects.
func sameInput(input, value *ast.Node, typeChecker *checker.Checker) bool {
	if input == value {
		return true
	}
	if ast.IsIdentifier(input) && ast.IsIdentifier(value) {
		binding := typeChecker.GetSymbolAtLocation(input)
		return binding != nil && binding == typeChecker.GetSymbolAtLocation(value)
	}
	left, hasLeft := coresyntaxast.MemberAccess(input)
	right, hasRight := coresyntaxast.MemberAccess(value)
	return hasLeft && hasRight && left.Name == right.Name && sameInput(skipOuter(left.Receiver), skipOuter(right.Receiver), typeChecker)
}

func validatesCast(inputs []*ast.Node, cast *ast.Node, typeChecker *checker.Checker, alias *ast.Node) bool {
	value := skipOuter(cast.Expression())
	owner := cast
	for ast.IsParenthesizedExpression(tsx.Parent(owner)) {
		owner = tsx.Parent(owner)
	}
	declaration := tsx.Parent(owner)
	var named *ast.Node
	if ast.IsVariableDeclaration(declaration) && tsx.Unreparse(declaration.Initializer()) == owner && ast.IsIdentifier(declaration.Name()) {
		named = declaration.Name()
	}
	for _, input := range inputs {
		if sameInput(input, value, typeChecker) || (alias != nil && sameInput(input, skipOuter(alias), typeChecker)) || (named != nil && sameInput(input, named, typeChecker)) {
			return true
		}
	}
	return false
}

// The value of a static property name: value, 'name': value or shorthand { name }.
func propertyValue(literal *ast.Node, name string) *ast.Node {
	if !ast.IsObjectLiteralExpression(literal) {
		return nil
	}
	for _, property := range literal.Properties() {
		if ast.IsShorthandPropertyAssignment(property) && property.Name().Text() == name {
			return property.Name()
		}
		staticName := ast.IsPropertyAssignment(property) && (ast.IsIdentifier(property.Name()) || ast.IsStringLiteral(property.Name()))
		if staticName && property.Name().Text() == name {
			return tsx.Unreparse(property.Initializer())
		}
	}
	return nil
}

// Fastify route options: { schema: { body: BodySchema } }, or { schema } naming a const with a body key.
func hasBodySchema(options *ast.Node) bool {
	schema := propertyValue(options, "schema")
	if schema == nil {
		return false
	}
	if object := coreresource2.ConstObjectNamed(schema); object != nil {
		schema = object
	}
	return propertyValue(schema, "body") != nil
}

func containsRouteValidator(middleware *ast.Node) bool {
	found := false
	relmisc.WalkNodes(middleware, func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) {
			return false
		}
		callee := skipOuter(node.Expression())
		found = IsValidatingCall(node, nil) || (ast.IsIdentifier(callee) && routeValidators[callee.Text()])
		return found
	}, nil)
	return found
}

// router.post('/', validate(schema), handler), fastify.post('/', { schema: { body } }, handler) and
// fastify.route({ schema: { body }, handler }) validate the body before the handler runs.
func routeValidates(handler *ast.Node) bool {
	parent := tsx.Parent(handler)
	if parent == nil {
		return false
	}
	if ast.IsPropertyAssignment(parent) {
		return hasBodySchema(tsx.Parent(parent))
	}
	if !ast.IsCallExpression(parent) || !slices.Contains(tsx.Arguments(parent), handler) {
		return false
	}
	for _, argument := range tsx.Arguments(parent) {
		if argument != handler && (hasBodySchema(argument) || containsRouteValidator(argument)) {
			return true
		}
	}
	return false
}

type guardTarget struct {
	text      string
	reference *ast.Node
	checker   *checker.Checker
}

func matchesGuard(value *ast.Node, target guardTarget) bool {
	checked := skipOuter(value)
	if target.reference == nil {
		return tsx.Text(ast.GetSourceFileOfNode(checked), checked) == target.text
	}
	return sameInput(checked, target.reference, target.checker)
}

func narrows(condition *ast.Node, target guardTarget, positive, allowAlias bool) bool {
	test := skipOuter(condition)
	if ast.IsPrefixUnaryExpression(test) && test.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		return narrows(test.AsPrefixUnaryExpression().Operand, target, !positive, allowAlias)
	}
	if allowAlias && target.reference != nil && ast.IsIdentifier(test) {
		alias := coreresource.ConstInitializerOf(coreresource2.BindingOf(test, target.checker))
		return alias != nil && narrows(alias, target, positive, false)
	}
	if ast.IsCallExpression(test) && positive && target.reference != nil {
		guarded := coreresource2.CheckedStringArgument(test, target.checker, coreresource2.StringCheckModePredicate)
		if guarded != nil && matchesGuard(guarded, target) {
			return true
		}
	}
	if ast.IsCallExpression(test) && ast.IsPropertyAccessExpression(test.Expression()) {
		method := test.Expression().Name().Text()
		arguments := tsx.Arguments(test)
		return positive && (method == "isArray" || method == "isBuffer") && len(arguments) == 1 && matchesGuard(arguments[0], target)
	}
	if !ast.IsBinaryExpression(test) {
		return false
	}
	binary := test.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	if (positive && operator == ast.KindAmpersandAmpersandToken) || (!positive && operator == ast.KindBarBarToken) {
		return narrows(binary.Left, target, positive, allowAlias) || narrows(binary.Right, target, positive, allowAlias)
	}
	if operator == ast.KindInstanceOfKeyword {
		return positive && matchesGuard(binary.Left, target)
	}
	if positive {
		if operator != ast.KindEqualsEqualsToken && operator != ast.KindEqualsEqualsEqualsToken {
			return false
		}
	} else if operator != ast.KindExclamationEqualsToken && operator != ast.KindExclamationEqualsEqualsToken {
		return false
	}
	checksType := func(operand, kind *ast.Node) bool {
		return ast.IsTypeOfExpression(operand) && matchesGuard(operand.Expression(), target) && ast.IsStringLiteralLike(kind) && (target.reference == nil || kind.Text() == "string")
	}
	return checksType(binary.Left, binary.Right) || checksType(binary.Right, binary.Left)
}

func exits(statement *ast.Node) bool {
	if ast.IsBlock(statement) {
		statements := tsx.Statements(statement)
		return len(statements) > 0 && exits(statements[len(statements)-1])
	}
	return ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement) || ast.IsContinueStatement(statement) || ast.IsBreakStatement(statement)
}

func assertsString(statement *ast.Node, target guardTarget) bool {
	if target.reference == nil || !ast.IsExpressionStatement(statement) {
		return false
	}
	call := skipOuter(statement.Expression())
	if !ast.IsCallExpression(call) || ast.IsOptionalChain(call) || !slices.ContainsFunc(tsx.Arguments(call), func(argument *ast.Node) bool { return matchesGuard(argument, target) }) {
		return false
	}
	argument := coreresource2.CheckedStringArgument(call, target.checker, coreresource2.StringCheckModeAssertion)
	return argument != nil && matchesGuard(argument, target)
}

// if (typeof req.body !== 'object') return; before the cast rejects every value the cast would mistype.
func hasRejectionGuardBefore(parent, child *ast.Node, target guardTarget) bool {
	if !ast.IsBlock(parent) && !ast.IsSourceFile(parent) && !ast.IsCaseClause(parent) && !ast.IsDefaultClause(parent) {
		return false
	}
	statements := tsx.Statements(parent)
	index := slices.Index(statements, child)
	if index <= 0 {
		return false
	}
	for position, statement := range statements[:index] {
		if (position == index-1 || (target.reference != nil && ast.IsIdentifier(target.reference))) && assertsString(statement, target) {
			return true
		}
		if ast.IsIfStatement(statement) {
			branch := statement.AsIfStatement()
			if branch.ElseStatement == nil && exits(branch.ThenStatement) && narrows(branch.Expression, target, false, true) {
				return true
			}
		}
	}
	return false
}

// if (typeof req.body === 'string') return req.body as string casts a value the condition already checked.
func isNarrowedBranch(cast *ast.Node, typeChecker *checker.Checker) bool {
	reference := skipOuter(cast)
	target := guardTarget{reference: reference, checker: typeChecker}
	if typeChecker == nil {
		target = guardTarget{text: tsx.Text(ast.GetSourceFileOfNode(reference), reference)}
	}
	for child, parent := cast, tsx.Parent(cast); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsFunctionLike(parent) {
			return false
		}
		var condition *ast.Node
		if ast.IsIfStatement(parent) && parent.AsIfStatement().ThenStatement == child {
			condition = parent.AsIfStatement().Expression
		}
		if ast.IsConditionalExpression(parent) && parent.AsConditionalExpression().WhenTrue == child {
			condition = parent.AsConditionalExpression().Condition
		}
		if condition != nil && narrows(condition, target, true, true) {
			return true
		}
		if hasRejectionGuardBefore(parent, child, target) {
			return true
		}
	}
	return false
}

// A write to a different top-level key leaves the candidate field intact.
// Computed writes and writes within the same branch are ambiguous.
func fieldAccess(reference *ast.Node) (access *ast.Node, key string, known bool) {
	root := sharedmisc.OutermostExpression(reference)
	access = root
	member, ok := coresyntaxast.MemberAccess(tsx.Parent(root))
	for parent := tsx.Parent(access); coreresource.IsAccess(parent) && tsx.Unreparse(parent.Expression()) == access; parent = tsx.Parent(access) {
		access = sharedmisc.OutermostExpression(parent)
	}
	return access, member.Name, ok && member.Receiver == root
}

func fallbackField(access *ast.Node) (variable, name, block *ast.Node) {
	value := tsx.Parent(access)
	if !ast.IsBinaryExpression(value) || value.AsBinaryExpression().Left != access || !ast.IsStringLiteralLike(skipOuter(value.AsBinaryExpression().Right)) {
		return nil, nil, nil
	}
	operator := value.AsBinaryExpression().OperatorToken.Kind
	if operator != ast.KindQuestionQuestionToken && operator != ast.KindBarBarToken {
		return nil, nil, nil
	}
	variable = tsx.Parent(sharedmisc.OutermostExpression(value))
	if ast.IsVariableDeclaration(variable) {
		block = tsx.Parent(tsx.Parent(tsx.Parent(variable)))
		if ast.IsBlock(block) && ast.IsIdentifier(variable.Name()) && coreresource.ConstInitializerOf(variable) != nil {
			return variable, variable.Name(), block
		}
	}
	return nil, nil, nil
}

func unguardedStringCall(reference, scope *ast.Node, typeChecker *checker.Checker) bool {
	receiver := sharedmisc.OutermostExpression(reference)
	member := tsx.Parent(receiver)
	method, ok := coresyntaxast.MemberAccess(member)
	if !ok || method.Receiver != receiver || !coreresource2.STRING_METHODS[method.Name] {
		return false
	}
	call := tsx.Parent(member)
	if !ast.IsCallExpression(call) || call.Expression() != member || call.AsCallExpression().QuestionDotToken != nil {
		return false
	}
	target := guardTarget{reference: reference, checker: typeChecker}
	for child := call; child != scope; child = tsx.Parent(child) {
		parent := tsx.Parent(child)
		if ast.IsFunctionLike(parent) && (coresyntaxast.ImmediateInvocation(parent) == nil || (ast.IsFunctionExpression(parent) && parent.AsFunctionExpression().AsteriskToken != nil)) {
			return false
		}
		if guardedStringUse(parent, child, target) {
			return false
		}
	}
	return true
}

func guardedStringUse(parent, child *ast.Node, target guardTarget) bool {
	if ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().Right == child {
		binary := parent.AsBinaryExpression()
		switch binary.OperatorToken.Kind {
		case ast.KindAmpersandAmpersandToken:
			return narrows(binary.Left, target, true, true)
		case ast.KindBarBarToken:
			return narrows(binary.Left, target, false, true)
		}
	}
	if ast.IsIfStatement(parent) && parent.AsIfStatement().Expression != child {
		return narrows(parent.AsIfStatement().Expression, target, parent.AsIfStatement().ThenStatement == child, true)
	}
	if ast.IsConditionalExpression(parent) && parent.AsConditionalExpression().Condition != child {
		return narrows(parent.AsConditionalExpression().Condition, target, parent.AsConditionalExpression().WhenTrue == child, true)
	}
	return hasRejectionGuardBefore(parent, child, target)
}

// A default string cannot make a nonzero numeric field safe to call string methods on.
func callsStringMethodOnField(cast *ast.Node, typeChecker *checker.Checker) bool {
	binding := tsx.Parent(sharedmisc.OutermostExpression(cast))
	if !ast.IsVariableDeclaration(binding) || !ast.IsIdentifier(binding.Name()) {
		return false
	}
	statement := tsx.Parent(tsx.Parent(binding))
	if !ast.IsVariableStatement(statement) || !ast.IsBlock(tsx.Parent(statement)) {
		return false
	}
	scope := tsx.Parent(statement)
	writes := map[string]bool{}
	for _, reference := range coresyntaxast.ReferencesOf(binding.Name(), scope, typeChecker) {
		if reference.Pos() < binding.End() {
			continue
		}
		access, key, known := fieldAccess(reference)
		if ast.IsAssignmentTarget(access) {
			if !known {
				return false
			}
			writes[key] = true
			continue
		}
		variable, name, block := fallbackField(access)
		if variable == nil || (len(writes) > 0 && (!known || writes[key])) || isNarrowedBranch(access, typeChecker) {
			continue
		}
		if coreresource2.ReplacedThroughAlias(variable, access, typeChecker) {
			continue
		}
		// Sibling blocks often reuse the same name. Consult only this const's lexical block.
		uses, _ := sharedmisc.IdentifiersByName(block).Get(name.Text())
		for _, use := range uses {
			if use.Pos() >= variable.End() && coreresource2.BindingOf(use, typeChecker) == variable && unguardedStringCall(use, scope, typeChecker) {
				return true
			}
		}
	}
	return false
}

// typeof obj.id === 'string' && obj.id.trim().length > 0: a guard can sit anywhere up the expression
// that holds the call, not only around the call itself.
func guardedAlongExpression(call *ast.Node, target guardTarget) bool {
	for child, parent := call, tsx.Parent(call); ast.IsExpression(parent); child, parent = parent, tsx.Parent(parent) {
		if guardedStringUse(parent, child, target) {
			return true
		}
	}
	return false
}

// value.field.trim() or value?.field?.includes(x) read straight off value, with no check of
// the value or the field around the call: a caller that sends a number or an object there makes the
// call throw.
func callsStringMethodOnFieldOf(value *ast.Node) bool {
	field := tsx.Parent(value)
	if !ast.IsExpression(field) {
		return false
	}
	access, ok := coresyntaxast.MemberAccess(field)
	if !ok || access.Receiver != value {
		return false
	}
	member := tsx.Parent(field)
	method, ok := coresyntaxast.MemberAccess(member)
	call := tsx.Parent(member)
	return ok && method.Receiver == field && coreresource2.STRING_METHODS[method.Name] &&
		ast.IsCallExpression(call) && call.Expression() == member &&
		!isNarrowedBranch(value, nil) && !isNarrowedBranch(field, nil) &&
		!guardedAlongExpression(call, guardTarget{text: tsx.Text(ast.GetSourceFileOfNode(field), field)})
}

// The fields of the cast value that the code overwrites, such as obj.id = 'safe', keyed by the position of
// the write; undefined when the whole value or an unknown field is replaced.
func fieldWrites(references []*ast.Node) map[string]int {
	writes := map[string]int{}
	for _, reference := range references {
		access, key, known := fieldAccess(reference)
		if !ast.IsAssignmentTarget(access) {
			continue
		}
		if !known {
			return nil
		}
		if previous, ok := writes[key]; !ok || reference.Pos() < previous {
			writes[key] = reference.Pos()
		}
	}
	return writes
}

// A field of the cast value, read directly or through the const it is assigned to, reaches a string
// method.
func fieldReachesStringMethod(cast *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.OutermostExpression(cast)
	if callsStringMethodOnFieldOf(value) {
		return true
	}
	binding := tsx.Parent(value)
	if !ast.IsVariableDeclaration(binding) || !ast.IsIdentifier(binding.Name()) || coreresource.ConstInitializerOf(binding) == nil {
		return false
	}
	scope := tsx.FindAncestor(binding, ast.IsBlock)
	if scope == nil {
		scope = ast.GetSourceFileOfNode(binding).AsNode()
	}
	references := coresyntaxast.ReferencesOf(binding.Name(), scope, typeChecker)
	writes := fieldWrites(references)
	if writes == nil {
		return false
	}
	// A read after the code wrote its own value into the field no longer shows the caller's value.
	for _, reference := range references {
		_, key, known := fieldAccess(reference)
		written, exists := writes[key]
		if (!known || !exists || reference.Pos() < written) && callsStringMethodOnFieldOf(sharedmisc.OutermostExpression(reference)) {
			return true
		}
	}
	return false
}

func soleJSONConst(statement *ast.Node) *ast.Node {
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 || !coresyntaxast.IsConstDeclaration(declarations[0]) {
		return nil
	}
	return declarations[0]
}

// Allow a catch only when it reports the failed destructuring as a server error.
func returnsJSONServerError(block, scope *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsTryStatement(block.Parent) || block.Parent.Parent != scope.Body() {
		return false
	}
	attempt := block.Parent.AsTryStatement()
	if attempt.TryBlock != block || attempt.FinallyBlock != nil || attempt.CatchClause == nil {
		return false
	}
	statements := tsx.Statements(attempt.CatchClause.AsCatchClause().Block)
	if len(statements) == 0 || !ast.IsReturnStatement(statements[len(statements)-1]) {
		return false
	}
	for _, statement := range statements[:len(statements)-1] {
		if soleJSONConst(statement) != nil {
			continue
		}
		if !ast.IsExpressionStatement(statement) || !ast.IsCallExpression(statement.Expression()) {
			return false
		}
		log, ok := coresyntaxast.MemberAccess(statement.Expression().Expression())
		if !ok || log.Name != "error" || !coresyntaxast.IsUnshadowedGlobal(log.Receiver, "console", typeChecker) {
			return false
		}
	}
	call := statements[len(statements)-1].Expression()
	if call == nil || !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 2 {
		return false
	}
	options := tsx.Arguments(call)[1]
	status := propertyValue(options, "status")
	if status == nil || len(options.Properties()) != 1 || !ast.IsNumericLiteral(status) || status.Text() != "500" {
		return false
	}
	member, ok := coresyntaxast.MemberAccess(call.Expression())
	if !ok || member.Name != "json" {
		return false
	}
	// A helper invoked to build the error message could itself exit the handler.
	for _, statement := range statements {
		interrupted := false
		relmisc.WalkNodes(statement, func(node *ast.Node) bool {
			interrupted = ast.IsAwaitExpression(node) || ast.IsNewExpression(node) ||
				(ast.IsCallExpression(node) && node != call && !ast.IsExpressionStatement(node.Parent))
			return interrupted
		}, nil)
		if interrupted {
			return false
		}
	}
	if coresyntaxast.IsUnshadowedGlobal(member.Receiver, "Response", typeChecker) {
		return true
	}
	binding := coresyntaxast.ResolveImportedBinding(member.Receiver, typeChecker, nil)
	return binding != nil && binding.Module == "next/server" && binding.Exported != nil && *binding.Exported == "NextResponse"
}

// JSON null is valid input. Destructuring it throws before a field guard can run.
func immediatelyDestructuresJSON(cast, value, scope *ast.Node, typeChecker *checker.Checker) bool {
	if typeChecker == nil || !ast.IsAwaitExpression(value) || !ast.IsFunctionLike(scope) {
		return false
	}
	receiver := jsonBodyReceiver(skipOuter(value.Expression()))
	if receiver == nil || !ast.IsIdentifier(receiver) {
		return false
	}
	parameter := coreresource2.BindingOf(receiver, typeChecker)
	if parameter == nil || parameter.Kind != ast.KindParameter || parameter.Parent != scope {
		return false
	}
	annotation := tsx.DeclaredType(parameter)
	if annotation == nil || !ast.IsTypeReferenceNode(annotation) || !coresyntaxast.IsUnshadowedGlobal(annotation.AsTypeReferenceNode().TypeName, "Request", typeChecker) {
		return false
	}
	// An earlier use may have checked a clone, passed the request elsewhere, or replaced it.
	references := coresyntaxast.ReferencesOf(parameter.Name(), scope, typeChecker)
	if len(references) == 0 || references[0] != receiver {
		return false
	}
	declaration := sharedmisc.OutermostExpression(cast).Parent
	if !ast.IsVariableDeclaration(declaration) || !coresyntaxast.IsConstDeclaration(declaration) {
		return false
	}
	statement := declaration.Parent.Parent
	block := statement.Parent
	if soleJSONConst(statement) != declaration || !ast.IsBlock(block) || (block != scope.Body() && !returnsJSONServerError(block, scope, typeChecker)) {
		return false
	}
	if ast.IsObjectBindingPattern(declaration.Name()) {
		return true
	}
	if !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	statements := tsx.Statements(block)
	index := slices.Index(statements, statement)
	if index < 0 || index+1 >= len(statements) {
		return false
	}
	next := soleJSONConst(statements[index+1])
	if next == nil || !ast.IsObjectBindingPattern(next.Name()) || next.Initializer() == nil {
		return false
	}
	source := skipOuter(next.Initializer())
	return ast.IsIdentifier(source) && coreresource2.BindingOf(source, typeChecker) == declaration
}

func CheckJsonCasts(context *rule.Context) {
	file := rel.RelativeFile(context)
	if !typescriptFile.Test(file) || coreresource.IsIgnoredSource(context.FS(), context.File, file) {
		return
	}
	if !hasJSONSource(context.Text) {
		return
	}
	inputsByScope := map[*ast.Node][]*ast.Node{}
	typeChecker := context.Checker
	relmisc.WalkNodes(context.File.AsNode(), func(node *ast.Node) bool {
		if !ast.IsAsExpression(node) && !ast.IsTypeAssertion(node) {
			return false
		}
		target := tsx.DeclaredType(node)
		if claimsNothing(target) {
			return false
		}
		value := skipOuter(node.Expression())
		var alias *ast.Node
		if ast.IsIdentifier(value) {
			alias = coreresource.ConstInitializerOf(coreresource2.BindingOf(value, typeChecker))
		}
		expression := value
		if alias != nil {
			expression = alias
		}
		source, fromRequest := jsonSourceOf(expression, target, typeChecker)
		if source == "" || isNarrowedBranch(node.Expression(), nil) {
			return false
		}
		scope := tsx.FindAncestor(tsx.Parent(node), ast.IsFunctionLike)
		if scope == nil {
			scope = context.File.AsNode()
		}
		if routeValidates(scope) {
			return false
		}
		inputs, ok := inputsByScope[scope]
		if !ok {
			inputs = validationArguments(scope, typeChecker)
			inputsByScope[scope] = inputs
		}
		if validatesCast(inputs, node, typeChecker, alias) {
			return false
		}
		finding := coreresource.FindingAt(context.File, file, node, jsonCastRuleID,
			"The "+string(source)+" is cast to `"+context.NodeText(target)+"` without being checked, so a missing or wrongly typed field passes the compiler and fails later, far from here. Validate it with a schema (zod, valibot, joi, typia) or a type guard before use.")
		contextualReason := ""
		switch {
		case isTypeParameterTarget(target, node):
			contextualReason = genericReason
		case coreresource2.IsBehindValidatorMiddleware(node):
			contextualReason = coreresource2.ROUTE_VALIDATOR_REASON
		case !fromRequest && !callsStringMethodOnField(node, typeChecker):
			contextualReason = localReason
		}
		// Confirmation is decided from the evidence alone; the settings withdraw it while a reason remains.
		confirmed := fromRequest && fieldReachesStringMethod(node, typeChecker)
		finding.SetIf(contextualReason != "", "contextualReason", contextualReason)
		if confirmed {
			finding.Set("confidence", "confirmed").Set("confidenceReason", requestBodyConfidenceReason)
		} else if fromRequest && alias == nil && contextualReason == "" && immediatelyDestructuresJSON(node, value, scope, typeChecker) {
			finding.Set("confidence", "confirmed").Set("confidenceReason", evidence.NullBodyDestructure)
		}
		context.Emit(finding)
		return false
	}, nil)
}
