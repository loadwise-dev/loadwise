package exposurecors

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// CorsNamespace names the CORS checks; the file prefix keeps the five check tables of this package apart.
var CorsNamespace model.SecurityCheckModule

const RuleId = "cors-credentials-any-origin"
const Message = "CORS allows credentials from any origin, so any website a user visits can call this API with their cookies. List the allowed origins explicitly."

// /.*/ and its anchored forms.
var matchEverythingPattern = jsre.MustCompile(`^\/\^?\.[*+]\$?\/[a-z]*$`, "")
var originHeaderPattern = jsre.MustCompile(`headers(?:\.origin|\[\s*['"]origin['"]\s*\])|\.(?:get|header)\(\s*['"]origin['"]\s*\)`, "i")

func headerSetters(name string) bool {
	return name == "setHeader" || name == "header" || name == "set" || name == "append"
}

// (origin, callback) => callback(null, true), or one that echoes the origin back, with no condition in between.
func isAlwaysAllowCallback(origin *ast.Node) bool {
	if !ast.IsArrowFunction(origin) && !ast.IsFunctionExpression(origin) {
		return false
	}
	parameters := tsx.Parameters(origin)
	if len(parameters) == 0 {
		return false
	}
	body := tsx.Unreparse(origin.Body())
	var bodyExpression *ast.Node
	if ast.IsBlock(body) {
		statements := tsx.Statements(body)
		if len(statements) != 1 {
			return false
		}
		only := statements[0]
		if ast.IsReturnStatement(only) || ast.IsExpressionStatement(only) {
			bodyExpression = only.Expression()
		}
	} else {
		bodyExpression = body
	}
	statement := unwrap(bodyExpression)
	if statement == nil {
		return false
	}
	if len(parameters) == 1 {
		return (!ast.IsBlock(body) || ast.IsReturnStatement(tsx.Statements(body)[0])) &&
			(secexposure.IsTrue(statement) || ast.IsIdentifier(statement) && statement.Text() == nodeText(parameters[0].Name()))
	}
	callback := parameters[1].Name()
	if !ast.IsIdentifier(callback) || !ast.IsCallExpression(statement) {
		return false
	}
	errorArgument, allowed := astkit.Argument(statement, 0), astkit.Argument(statement, 1)
	callee := tsx.Unreparse(statement.Expression())
	answersCallback := ast.IsIdentifier(callee) && callee.Text() == callback.Text()
	if !answersCallback || errorArgument == nil || errorArgument.Kind != ast.KindNullKeyword || allowed == nil {
		return false
	}
	answer := unwrap(allowed)
	return secexposure.IsTrue(answer) || ast.IsIdentifier(answer) && answer.Text() == nodeText(parameters[0].Name())
}

func allowsAnyOrigin(origin *ast.Node) bool {
	if origin == nil {
		return false
	}
	if ast.IsStringLiteralLike(origin) {
		return origin.Text() == "*"
	}
	if secexposure.IsTrue(origin) {
		return true
	}
	if ast.IsRegularExpressionLiteral(origin) {
		return matchEverythingPattern.Test(origin.Text())
	}
	return isAlwaysAllowCallback(origin)
}

func isNodeEnvironment(expression *ast.Node, context *model.SecurityRuleContext) bool {
	environment := unwrap(expression)
	if !ast.IsPropertyAccessExpression(environment) && !ast.IsElementAccessExpression(environment) {
		return false
	}
	if name, _ := coresyntaxast.StaticMemberName(environment); name != "NODE_ENV" {
		return false
	}
	env := unwrap(environment.Expression())
	if !ast.IsPropertyAccessExpression(env) && !ast.IsElementAccessExpression(env) {
		return false
	}
	process := unwrap(env.Expression())
	name, _ := coresyntaxast.StaticMemberName(env)
	return name == "env" && coresyntaxast.IsUnshadowedGlobal(process, "process", context.Checker)
}

func isDevelopmentLiteral(expression *ast.Node) bool {
	value := unwrap(expression)
	return ast.IsStringLiteralLike(value) && value.Text() == "development"
}

// Bounds the const isDev chain followed from a condition.
const maxFlagDepth = 4

func impliesDevelopment(expression *ast.Node, truth bool, context *model.SecurityRuleContext, depth int) bool {
	condition := unwrap(expression)
	if ast.IsPrefixUnaryExpression(condition) && condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		return impliesDevelopment(condition.AsPrefixUnaryExpression().Operand, !truth, context, depth)
	}
	// Imported, let and parameter flags have no visible initializer and stay unproven.
	if ast.IsIdentifier(condition) {
		if depth >= maxFlagDepth {
			return false
		}
		initializer := sharedmisc.ConstInitializer(condition, context.Checker)
		return initializer != nil && impliesDevelopment(initializer, truth, context, depth+1)
	}
	if !ast.IsBinaryExpression(condition) {
		return false
	}
	binary := condition.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	left, right := binary.Left, binary.Right
	if operator == ast.KindAmpersandAmpersandToken || operator == ast.KindBarBarToken {
		eitherSideProves := (operator == ast.KindAmpersandAmpersandToken) == truth
		if eitherSideProves {
			return impliesDevelopment(left, truth, context, depth) || impliesDevelopment(right, truth, context, depth)
		}
		return impliesDevelopment(left, truth, context, depth) && impliesDevelopment(right, truth, context, depth)
	}
	// Loose equality between two strings never coerces, so == behaves like === here.
	provesDevelopment := operator == ast.KindEqualsEqualsEqualsToken || operator == ast.KindEqualsEqualsToken
	if !truth {
		provesDevelopment = operator == ast.KindExclamationEqualsEqualsToken || operator == ast.KindExclamationEqualsToken
	}
	if !provesDevelopment {
		return false
	}
	return isDevelopmentLiteral(right) && isNodeEnvironment(left, context) || isDevelopmentLiteral(left) && isNodeEnvironment(right, context)
}

// A missing environment or an unverified mode flag can still reach a deployed route.
func UnderDevelopmentGuard(node *ast.Node, context *model.SecurityRuleContext) bool {
	for _, branch := range secexposure.EnclosingBranches(node) {
		if impliesDevelopment(branch.Condition, branch.Branch == secexposure.EnclosingBranchTrue, context, 0) {
			return true
		}
	}
	for _, condition := range secexposure.PrecedingExitGuards(node) {
		if impliesDevelopment(condition, false, context, 0) {
			return true
		}
	}
	return false
}

func checkOptions(optionsExpression *ast.Node, context *model.SecurityRuleContext) {
	options := secexposure.ObjectLiteralOf(optionsExpression, context.Checker)
	if options == nil {
		return
	}
	CheckOriginOption(options, context)
	origin := secexposure.LiteralsFindProperty(options, "origin")
	credentials := secexposure.LiteralsFindProperty(options, "credentials")
	if origin == nil || credentials == nil || !secexposure.IsTrue(credentials.Value) || !allowsAnyOrigin(origin.Value) {
		return
	}
	if UnderDevelopmentGuard(optionsExpression, context) || UnderDevelopmentGuard(origin.Property, context) {
		return
	}
	var details *rule.Object
	// A literal "*" is refused by browsers with credentials; true and an always-allowing callback send the caller's
	// own origin back.
	if !ast.IsStringLiteralLike(origin.Value) && !underEnvironmentCondition(optionsExpression) && !underEnvironmentCondition(origin.Property) {
		details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.AnyOriginReflectedWithCredentials)
	}
	context.Report(origin.Property, RuleId, Message, "", details)
}

func isCorsMiddleware(call *ast.Node, context *model.SecurityRuleContext) bool {
	callee := unwrap(call.Expression())
	if !ast.IsIdentifier(callee) {
		return false
	}
	binding := securitybindings.ImportedFrom(callee, context.Checker)
	return binding != nil && (binding.Module == "cors" || binding.Module == "@koa/cors")
}

func isFastifyCorsRegistration(call *ast.Node, context *model.SecurityRuleContext) bool {
	plugin := unwrap(astkit.Argument(call, 0))
	method, _ := secexposure.MethodName(call)
	if method != "register" || plugin == nil || !ast.IsIdentifier(plugin) {
		return false
	}
	binding := securitybindings.ImportedFrom(plugin, context.Checker)
	return binding != nil && (binding.Module == "@fastify/cors" || binding.Module == "fastify-cors")
}

// res.setHeader('Access-Control-Allow-Origin', req.headers.origin) with credentials allowed in the same function.
func checkManualHeaders(call *ast.Node, context *model.SecurityRuleContext) {
	setter, _ := secexposure.MethodName(call)
	if !headerSetters(setter) || len(tsx.Arguments(call)) < 2 {
		return
	}
	name, value := astkit.Argument(call, 0), astkit.Argument(call, 1)
	if !ast.IsStringLiteralLike(name) || jskit.ToLowerCase(name.Text()) != "access-control-allow-origin" {
		return
	}
	if !isOriginHeader(value, context) {
		return
	}
	if UnderDevelopmentGuard(call, context) || IsAllowlistedOrigin(call, nodeText(unwrap(value)), context.Checker) {
		return
	}
	scope := tsx.FindAncestor(call, ast.IsFunctionLike)
	if scope != nil && allowsCredentials(scope) {
		context.Report(call, RuleId, Message, "", nil)
	}
}

type originCheck struct {
	text    string
	checker *checker.Checker
}

// A negated membership test in an early-exit guard (!allowed.includes(origin), allowed.indexOf(origin) === -1).
func rejectsNonMember(condition *ast.Node, origin originCheck) bool {
	node := unwrap(condition)
	if ast.IsPrefixUnaryExpression(node) && node.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		return testsMembership(node.AsPrefixUnaryExpression().Operand, origin)
	}
	if !ast.IsBinaryExpression(node) {
		return false
	}
	binary := node.AsBinaryExpression()
	switch binary.OperatorToken.Kind {
	case ast.KindBarBarToken:
		return rejectsNonMember(binary.Left, origin) || rejectsNonMember(binary.Right, origin)
	case ast.KindAmpersandAmpersandToken:
		return rejectsNonMember(binary.Left, origin) && rejectsNonMember(binary.Right, origin)
	}
	left := unwrap(binary.Left)
	comparison := nodeText(binary.OperatorToken) + " " + nodeText(tsx.Unreparse(binary.Right))
	if !ast.IsCallExpression(left) {
		return false
	}
	method, _ := secexposure.MethodName(left)
	return method == "indexOf" && (comparison == "=== -1" || comparison == "== -1" || comparison == "< 0") && passesOrigin(left, origin)
}

// The echoed origin sits in the true branch of a membership test, or after an early-exit guard that rejects non-members.
func IsAllowlistedOrigin(node *ast.Node, text string, checker *checker.Checker) bool {
	origin := originCheck{text, checker}
	for _, branch := range secexposure.EnclosingBranches(node) {
		if branch.Branch == secexposure.EnclosingBranchTrue && testsMembership(branch.Condition, origin) {
			return true
		}
	}
	for _, condition := range secexposure.PrecedingExitGuards(node) {
		if rejectsNonMember(condition, origin) {
			return true
		}
	}
	return false
}

// A positive membership test in the condition, outside any negation.
func testsMembership(condition *ast.Node, origin originCheck) bool {
	node := unwrap(condition)
	if ast.IsBinaryExpression(node) {
		binary := node.AsBinaryExpression()
		switch binary.OperatorToken.Kind {
		case ast.KindAmpersandAmpersandToken:
			return testsMembership(binary.Left, origin) || testsMembership(binary.Right, origin)
		case ast.KindBarBarToken:
			return testsMembership(binary.Left, origin) && testsMembership(binary.Right, origin)
		}
		left := unwrap(binary.Left)
		comparison := nodeText(binary.OperatorToken) + " " + nodeText(tsx.Unreparse(binary.Right))
		if !ast.IsCallExpression(left) {
			return false
		}
		method, _ := secexposure.MethodName(left)
		return method == "indexOf" && (comparison == "> -1" || comparison == "!== -1" || comparison == "!= -1" || comparison == ">= 0") && passesOrigin(left, origin)
	}
	if !ast.IsCallExpression(node) {
		return false
	}
	method, _ := secexposure.MethodName(node)
	return (method == "includes" || method == "has" || method == "test" || method == "some") && passesOrigin(node, origin)
}

func passesOrigin(call *ast.Node, origin originCheck) bool {
	first := astkit.Argument(call, 0)
	if first == nil {
		return false
	}
	value := unwrap(first)
	method, _ := secexposure.MethodName(call)
	callee := unwrap(call.Expression())
	if (method == "includes" || method == "indexOf") && (ast.IsPropertyAccessExpression(callee) || ast.IsElementAccessExpression(callee)) {
		receiver := unwrap(callee.Expression())
		if origin.checker.GetTypeAtLocation(receiver).Flags()&checker.TypeFlagsStringLike != 0 {
			return false
		}
		list := receiver
		if ast.IsIdentifier(receiver) {
			list = unwrap(sharedmisc.ConstInitializer(receiver, origin.checker))
		}
		if list != nil && (ast.IsStringLiteralLike(list) || ast.IsTemplateExpression(list)) {
			return false
		}
	}
	if method != "some" {
		return nodeText(value) == origin.text
	}
	if !ast.IsArrowFunction(value) && !ast.IsFunctionExpression(value) {
		return false
	}
	// Promises and iterators are truthy regardless of the comparison in their bodies.
	if ast.IsFunctionExpression(value) && value.AsFunctionExpression().AsteriskToken != nil || ast.HasSyntacticModifier(value, ast.ModifierFlagsAsync) {
		return false
	}
	parameters := tsx.Parameters(value)
	if len(parameters) == 0 || !ast.IsIdentifier(parameters[0].Name()) {
		return false
	}
	entry := parameters[0].Name()
	for _, parameter := range parameters {
		if nodeText(parameter.Name()) == origin.text {
			return false
		}
	}
	body := tsx.Unreparse(value.Body())
	var predicate *ast.Node
	if ast.IsBlock(body) {
		statements := tsx.Statements(body)
		if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) || statements[0].Expression() == nil {
			return false
		}
		predicate = unwrap(statements[0].Expression())
	} else {
		predicate = unwrap(body)
	}
	if ast.IsBinaryExpression(predicate) && predicate.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsEqualsEqualsToken {
		left := nodeText(unwrap(predicate.AsBinaryExpression().Left))
		right := nodeText(unwrap(predicate.AsBinaryExpression().Right))
		return left == entry.Text() && right == origin.text || right == entry.Text() && left == origin.text
	}
	if !ast.IsCallExpression(predicate) {
		return false
	}
	if name, _ := secexposure.MethodName(predicate); name != "test" {
		return false
	}
	predicateCallee := unwrap(predicate.Expression())
	tested := unwrap(astkit.Argument(predicate, 0))
	return ast.IsPropertyAccessExpression(predicateCallee) && nodeText(unwrap(predicateCallee.Expression())) == entry.Text() && tested != nil && nodeText(tested) == origin.text
}

func isOriginHeader(expression *ast.Node, context *model.SecurityRuleContext) bool {
	node := unwrap(expression)
	if !ast.IsIdentifier(node) {
		return originHeaderPattern.Test(nodeText(node))
	}
	symbol := context.Checker.GetSymbolAtLocation(node)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if ast.IsVariableDeclaration(declaration) && declaration.Initializer() != nil {
		return originHeaderPattern.Test(nodeText(tsx.Unreparse(declaration.Initializer())))
	}
	if !ast.IsBindingElement(declaration) || !ast.IsObjectBindingPattern(tsx.Parent(declaration)) {
		return false
	}
	binding := tsx.Parent(tsx.Parent(declaration))
	key := node.Text()
	if property := declaration.AsBindingElement().PropertyName; property != nil {
		key, _ = coresyntaxast.StaticPropertyName(property, nil)
	}
	if key != "origin" || !ast.IsVariableDeclaration(binding) || binding.Initializer() == nil {
		return false
	}
	name, _ := coresyntaxast.StaticMemberName(unwrap(binding.Initializer()))
	return name == "headers"
}

// allowsCredentials reports whether code of the function, or of a function nested in it, sets the credentials header.
// A nested function that takes the response as its own parameter answers another request.
func allowsCredentials(scope *ast.Node) bool {
	found := false
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if found || node == nil {
			return
		}
		if ast.IsBlock(node) {
			for _, statement := range tsx.Statements(node) {
				visit(statement)
				if found || ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement) {
					break
				}
			}
			return
		}
		if ast.IsIfStatement(node) {
			visit(node.Expression())
			condition := unwrap(node.Expression())
			if !secexposure.IsFalse(condition) {
				visit(node.AsIfStatement().ThenStatement)
			}
			if !secexposure.IsTrue(condition) {
				visit(node.AsIfStatement().ElseStatement)
			}
			return
		}
		if ast.IsCallExpression(node) {
			if setter, _ := secexposure.MethodName(node); headerSetters(setter) {
				name, value := astkit.Argument(node, 0), astkit.Argument(node, 1)
				found = name != nil && ast.IsStringLiteralLike(name) && jskit.ToLowerCase(name.Text()) == "access-control-allow-credentials" &&
					value != nil && (secexposure.IsTrue(unwrap(value)) || ast.IsStringLiteralLike(value) && value.Text() == "true") &&
					!answersNestedRequest(node, scope)
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return found
}

// answersNestedRequest: the header is set on a parameter of a function nested in the scope.
func answersNestedRequest(setter *ast.Node, scope *ast.Node) bool {
	response, named := secexposure.ChainRootName(setter)
	if !named {
		return false
	}
	return tsx.FindAncestor(setter, func(node *ast.Node) bool {
		return node == scope || ast.IsFunctionLike(node) && slices.ContainsFunc(tsx.Parameters(node), func(parameter *ast.Node) bool {
			return ast.IsIdentifier(parameter.Name()) && parameter.Name().Text() == response
		})
	}) != scope
}

func checkCall(call *ast.Node, context *model.SecurityRuleContext) {
	if isCorsMiddleware(call, context) || isEnableCorsCall(call) {
		checkOptions(astkit.Argument(call, 0), context)
	} else if isFastifyCorsRegistration(call, context) {
		checkOptions(astkit.Argument(call, 1), context)
	}
	checkManualHeaders(call, context)
	checkTestCall(call, context)
}

func isEnableCorsCall(call *ast.Node) bool {
	method, _ := secexposure.MethodName(call)
	return method == "enableCors"
}

// { cors: { origin: '*', credentials: true } } for NestFactory.create, Apollo, Yoga, socket.io and gateways.
func checkCorsProperty(property *ast.Node, context *model.SecurityRuleContext) {
	if ast.IsIdentifier(property.Name()) && property.Name().Text() == "cors" {
		checkOptions(tsx.Unreparse(property.Initializer()), context)
	}
}
