package exposurecors

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ErrorResponsesNamespace names the error response checks (see CorsNamespace).
var ErrorResponsesNamespace model.SecurityCheckModule

// The stack of an error, or a whole error object, goes back to the client.
const errorResponsesRuleId = "error-stack-in-response"
const stackMessage = "This response includes the error stack, which reveals file paths, dependencies and code structure. Log the error server-side and return a generic message."
const wholeErrorReason = "A whole error object is returned; confirm it exposes no stack or internal details."

func bodyWriters(name string) bool {
	return name == "send" || name == "json" || name == "end"
}

const expressErrorHandlerParameterCount = 4

// (err, req, res, next): one of the other parameters carries an Express name, unused ones often with a "_".
var expressHandlerParameterName = jsre.MustCompile(`^_*(?:req|request|res|response|next)$`, "")

func isNestException(expression *ast.Node, context *model.SecurityRuleContext) bool {
	callee := unwrap(expression)
	if !ast.IsIdentifier(callee) || !strings.HasSuffix(callee.Text(), "Exception") {
		return false
	}
	binding := securitybindings.ImportedFrom(callee, context.Checker)
	return binding != nil && binding.Module == "@nestjs/common"
}

func isCatchVariable(declaration *ast.Node) bool {
	return ast.IsVariableDeclaration(declaration) && ast.IsCatchClause(tsx.Parent(declaration))
}

func isPrimitiveTypeNode(typeNode *ast.Node) bool {
	return typeNode != nil && (typeNode.Kind == ast.KindStringKeyword || typeNode.Kind == ast.KindNumberKeyword || typeNode.Kind == ast.KindBooleanKeyword)
}

// (err, req, res, next): the Express error-handler shape. Any four-parameter function is not one.
func isErrorHandlerParameter(declaration *ast.Node) bool {
	if !ast.IsParameterDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) || isPrimitiveTypeNode(tsx.DeclaredType(declaration)) {
		return false
	}
	parameters := tsx.Parameters(tsx.Parent(declaration))
	if len(parameters) != expressErrorHandlerParameterCount || parameters[0] != declaration {
		return false
	}
	matchedExpressNames := 0
	for _, parameter := range parameters[1:] {
		if ast.IsIdentifier(parameter.Name()) && expressHandlerParameterName.Test(parameter.Name().Text()) {
			matchedExpressNames++
		}
	}
	return matchedExpressNames >= 2
}

// The type is Error or extends it. A plain object with message and stack fields is not an error.
func isErrorDerived(valueType *checker.Type, typeChecker *checker.Checker, seen map[*checker.Type]bool) bool {
	if seen[valueType] {
		return false
	}
	seen[valueType] = true
	if valueType.IsUnion() || valueType.IsIntersection() {
		return slices.ContainsFunc(valueType.Types(), func(member *checker.Type) bool {
			return isErrorDerived(member, typeChecker, seen)
		})
	}
	if symbol := valueType.Symbol(); symbol != nil && symbol.Name == "Error" {
		return true
	}
	target := valueType
	if valueType.Flags()&checker.TypeFlagsObject != 0 && valueType.ObjectFlags()&checker.ObjectFlagsReference != 0 && valueType.Target() != nil {
		target = valueType.Target()
	}
	if target.ObjectFlags()&checker.ObjectFlagsClassOrInterface == 0 {
		return false
	}
	return slices.ContainsFunc(typeChecker.GetBaseTypes(target), func(base *checker.Type) bool {
		return isErrorDerived(base, typeChecker, seen)
	})
}

func isErrorTyped(identifier *ast.Node, typeChecker *checker.Checker) bool {
	return isErrorDerived(typeChecker.GetTypeAtLocation(identifier), typeChecker, make(map[*checker.Type]bool))
}

func errorValueDeclaration(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	var symbol *ast.Symbol
	if parent := tsx.Parent(identifier); ast.IsShorthandPropertyAssignment(parent) {
		symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
	} else {
		symbol = typeChecker.GetSymbolAtLocation(identifier)
	}
	if symbol == nil {
		return nil
	}
	return symbol.ValueDeclaration
}

func isWholeError(identifier *ast.Node, typeChecker *checker.Checker) bool {
	declaration := errorValueDeclaration(identifier, typeChecker)
	return declaration != nil && (isCatchVariable(declaration) || isErrorHandlerParameter(declaration) || isErrorTyped(identifier, typeChecker))
}

// The .stack reads anywhere inside the expression.
func findStackReads(expression *ast.Node, found []*ast.Node) []*ast.Node {
	node := unwrap(expression)
	if node == nil {
		return found
	}
	if ast.IsPropertyAccessExpression(node) && node.Name().Text() == "stack" {
		return append(found, node)
	}
	if ast.IsFunctionLike(node) {
		return found
	}
	tsx.ForEachChild(node, func(child *ast.Node) {
		found = findStackReads(child, found)
	})
	return found
}

// Error objects placed in the body as a whole: the value itself, an object property, a spread or an array item.
func findWholeErrors(expression *ast.Node, typeChecker *checker.Checker, found []*ast.Node) []*ast.Node {
	node := unwrap(expression)
	if node == nil {
		return found
	}
	switch node.Kind {
	case ast.KindIdentifier:
		if isWholeError(node, typeChecker) {
			found = append(found, node)
		}
	case ast.KindObjectLiteralExpression:
		for _, property := range node.Properties() {
			switch property.Kind {
			case ast.KindShorthandPropertyAssignment:
				if isWholeError(property.Name(), typeChecker) {
					found = append(found, property)
				}
			case ast.KindPropertyAssignment:
				found = findWholeErrors(property.Initializer(), typeChecker, found)
			case ast.KindSpreadAssignment:
				found = findWholeErrors(property.Expression(), typeChecker, found)
			}
		}
	case ast.KindArrayLiteralExpression:
		for _, element := range node.Elements() {
			found = findWholeErrors(element, typeChecker, found)
		}
	case ast.KindConditionalExpression:
		conditional := node.AsConditionalExpression()
		name, negated, narrowed := instanceofErrorTest(conditional.Condition)
		// err instanceof Error ? err.message : err: skip the branch known not to be an Error.
		for index, branch := range []*ast.Node{conditional.WhenTrue, conditional.WhenFalse} {
			value := unwrap(branch)
			if narrowed && (index == 0) == negated && ast.IsIdentifier(value) && value.Text() == name {
				continue
			}
			found = findWholeErrors(branch, typeChecker, found)
		}
	}
	return found
}

// x instanceof Error or !(x instanceof Error): the tested name, and whether the test is negated.
func instanceofErrorTest(condition *ast.Node) (name string, negated, ok bool) {
	node := unwrap(condition)
	for ast.IsPrefixUnaryExpression(node) && node.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		negated = !negated
		node = unwrap(node.AsPrefixUnaryExpression().Operand)
	}
	if !ast.IsBinaryExpression(node) || node.AsBinaryExpression().OperatorToken.Kind != ast.KindInstanceOfKeyword {
		return "", false, false
	}
	value := unwrap(node.AsBinaryExpression().Left)
	if !ast.IsIdentifier(value) || nodeText(unwrap(node.AsBinaryExpression().Right)) != "Error" {
		return "", false, false
	}
	return value.Text(), negated, true
}

// project.stack on a typed object without a message is application data, such as a tech stack
// or an undo stack. Untyped, any and unknown owners stay reported.
func isApplicationDataStack(read *ast.Node, typeChecker *checker.Checker) bool {
	owner := typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(tsx.Unreparse(read.Expression())))
	if owner.Flags()&checker.TypeFlagsObject == 0 || isErrorDerived(owner, typeChecker, make(map[*checker.Type]bool)) {
		return false
	}
	return typeChecker.GetPropertyOfType(owner, "message") == nil
}

func importedProductionGuard(read *ast.Node, typeChecker *checker.Checker) string {
	parent := tsx.Parent(read)
	if !ast.IsConditionalExpression(parent) {
		return ""
	}
	conditional := parent.AsConditionalExpression()
	if tsx.Unreparse(conditional.WhenFalse) != read || !coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(conditional.WhenTrue), "undefined", typeChecker) {
		return ""
	}
	binding := securitybindings.ImportedFrom(tsx.Unreparse(conditional.Condition), typeChecker)
	if binding != nil && binding.Exported != nil && *binding.Exported == "IS_PRODUCTION" {
		return "The stack is omitted when the imported production flag is set. Verify that flag in deployed environments."
	}
	return ""
}

func CheckStackReads(body *ast.Node, context *model.SecurityRuleContext) {
	for _, read := range findStackReads(body, nil) {
		if !secexposure.UnderNonProductionGuard(read) && !isApplicationDataStack(read, context.Checker) {
			reason := importedProductionGuard(read, context.Checker)
			var details *rule.Object
			// `.stack` can be any property (a technology stack, a call stack the app keeps); only an error's is proven.
			if owner := unwrap(read.Expression()); reason == "" && sentAsText(read, body) && ast.IsIdentifier(owner) &&
				isWholeError(owner, context.Checker) && !underEnvironmentCondition(read) {
				details = confirmedStack()
			}
			context.Report(read, errorResponsesRuleId, stackMessage, reason, details)
		}
	}
}

func CheckBody(body *ast.Node, context *model.SecurityRuleContext) {
	if secexposure.UnderNonProductionGuard(body) {
		return
	}
	CheckStackReads(body, context)
	for _, wholeError := range findWholeErrors(body, context.Checker, nil) {
		if !secexposure.UnderNonProductionGuard(wholeError) {
			context.Report(wholeError, errorResponsesRuleId, stackMessage, wholeErrorReason, nil)
		}
	}
}

// sentAsText reports whether the read itself ends up in body. A call may hash, redact or test the stack, and a
// condition may keep it out of most responses.
func sentAsText(read, body *ast.Node) bool {
	for node := sharedmisc.OutermostExpression(read); node != nil; node = sharedmisc.OutermostExpression(node) {
		if unwrap(node) == unwrap(body) {
			return true
		}
		parent := tsx.Parent(node)
		switch {
		case ast.IsPropertyAssignment(parent), ast.IsObjectLiteralExpression(parent), ast.IsArrayLiteralExpression(parent),
			ast.IsTemplateSpan(parent), ast.IsTemplateExpression(parent):
		case ast.IsBinaryExpression(parent):
			switch parent.AsBinaryExpression().OperatorToken.Kind {
			case ast.KindPlusToken, ast.KindBarBarToken, ast.KindQuestionQuestionToken:
			default:
				return false
			}
		case ast.IsCallExpression(parent):
			if callee := nodeText(unwrap(parent.Expression())); callee != "String" && callee != "JSON.stringify" {
				return false
			}
		default:
			return false
		}
		node = parent
	}
	return false
}

func confirmedStack() *rule.Object {
	return rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.ErrorStackInResponse)
}

const errorhandlerMiddlewareMessage = "The `errorhandler` middleware sends full error stack traces to clients and is registered outside a development-only guard. Wrap it in a `NODE_ENV === 'development'` check or remove it in production."

func registersMiddleware(call *ast.Node) bool {
	if !ast.IsCallExpression(call) {
		return false
	}
	method, _ := secexposure.MethodName(call)
	return method == "use"
}

func reportErrorhandler(call *ast.Node, context *model.SecurityRuleContext) {
	if secexposure.UnderNonProductionGuard(call) {
		return
	}
	var details *rule.Object
	// Held in a variable, it may be registered under a condition elsewhere.
	if registersMiddleware(tsx.Parent(sharedmisc.OutermostExpression(call))) && !underEnvironmentCondition(call) {
		details = confirmedStack()
	}
	context.Report(call, errorResponsesRuleId, errorhandlerMiddlewareMessage, "", details)
}

func errorResponsesCheckCall(call *ast.Node, context *model.SecurityRuleContext) {
	callee := unwrap(call.Expression())
	if ast.IsIdentifier(callee) {
		if binding := securitybindings.ImportedFrom(callee, context.Checker); binding != nil && binding.Module == "errorhandler" {
			reportErrorhandler(call, context)
			return
		}
	}
	if !ast.IsPropertyAccessExpression(callee) {
		return
	}
	name := callee.Name().Text()
	receiver := unwrap(callee.Expression())
	rootName, _ := secexposure.ChainRootName(receiver)
	writesBody := bodyWriters(name) && (rootName == "res" || rootName == "response" || rootName == "reply") ||
		name == "json" && ast.IsIdentifier(receiver) && (receiver.Text() == "Response" || receiver.Text() == "NextResponse")
	if !writesBody {
		return
	}
	for _, value := range tsx.Arguments(call) {
		CheckBody(tsx.Unreparse(value), context)
	}
	if isServerErrorChain(receiver) {
		for _, value := range tsx.Arguments(call) {
			CheckDatabaseBody(tsx.Unreparse(value), context, false)
		}
	}
}

// err.message or a whole err from a database failure goes back to the client.
const databaseRuleId = "database-error-in-response"
const databaseMessage = "This response may expose a database error to the client. Driver errors can reveal table, column and constraint names. Log the error server-side and return a generic message."
const middlewareReason = "This error handler may receive errors that did not come from the database; confirm it does not forward driver messages."

func driverErrorNames(name string) bool {
	switch name {
	case "PrismaClientKnownRequestError", "PrismaClientUnknownRequestError", "PrismaClientValidationError", "QueryFailedError", "MongoServerError", "DatabaseError":
		return true
	}
	return false
}

var databaseModulePattern = jsre.MustCompile(`^(?:@prisma\/client|typeorm|sequelize|sequelize-typescript|mongoose|mongodb|pg|mysql2?|mysql2\/promise|knex|drizzle-orm(?:\/.*)?|@mikro-orm\/.*)$`, "")

func otherDatabaseDependencies(name string) bool {
	switch name {
	case "@neondatabase/serverless", "@sequelize/core", "@vercel/postgres", "better-sqlite3", "kysely", "pg-pool", "pg-promise", "postgres", "sqlite3":
		return true
	}
	return false
}

var databaseNamePattern = jsre.MustCompile(`^(?:db|database|knex|pool|pg|mysql|mysql2|dataSource|entityManager|em|manager|connection|conn)$|prisma|typeorm|sequelize|knex|mongoose|drizzle|(?:Repository|Repo|Model|Db|Pool)$`, "i")

func ormMethods(name string) bool {
	switch name {
	case "findOne", "findAll", "findByPk", "findMany", "findUnique", "findFirst", "findOneBy", "findBy", "findById", "findOneAndUpdate",
		"findByIdAndUpdate", "create", "save", "destroy", "bulkCreate", "insertMany", "updateOne", "deleteOne":
		return true
	}
	return false
}

var serverErrorStatusName = jsre.MustCompile(`INTERNAL_SERVER_ERROR|SERVICE_UNAVAILABLE|BAD_GATEWAY`, "")

const serverErrorStatusMinimum = 500

// Names along a call chain: this.prisma.user.create(...) -> prisma, user, create.
func chainNames(expression *ast.Node) []string {
	var names []string
	node := unwrap(expression)
	for node != nil {
		if ast.IsCallExpression(node) {
			node = unwrap(node.Expression())
		} else if ast.IsPropertyAccessExpression(node) {
			names = append(names, node.Name().Text())
			node = unwrap(node.Expression())
		} else {
			if ast.IsIdentifier(node) {
				names = append(names, node.Text())
			}
			break
		}
	}
	slices.Reverse(names)
	return names
}

func isCommandFactory(call *ast.Node, names []string) bool {
	parent := tsx.Parent(call)
	if len(names) != 2 || !strings.HasSuffix(names[0], "Command") || names[1] != "create" ||
		!ast.IsCallExpression(parent) || astkit.Argument(parent, 0) != call {
		return false
	}
	method, _ := secexposure.MethodName(parent)
	return method == "execute"
}

var startsWithUppercase = jsre.MustCompile(`^[A-Z]`, "")

func isDatabaseCall(call *ast.Node, context *model.SecurityRuleContext) bool {
	names := chainNames(call.Expression())
	root := unwrap(call.Expression())
	if rootIdentifier := chainRootIdentifier(root); rootIdentifier != nil {
		if binding := securitybindings.ImportedFrom(rootIdentifier, context.Checker); binding != nil && databaseModulePattern.Test(binding.Module) {
			return true
		}
	}
	if len(names) == 0 {
		return false
	}
	if slices.ContainsFunc(names[:len(names)-1], databaseNamePattern.Test) {
		return true
	}
	if isCommandFactory(call, names) {
		return false
	}
	return startsWithUppercase.Test(names[0]) && ormMethods(names[len(names)-1])
}

func chainRootIdentifier(expression *ast.Node) *ast.Node {
	node := unwrap(expression)
	for node != nil && (ast.IsPropertyAccessExpression(node) || ast.IsCallExpression(node)) {
		node = unwrap(node.Expression())
	}
	if node != nil && ast.IsIdentifier(node) {
		return node
	}
	return nil
}

func awaitsDatabaseCall(node *ast.Node, context *model.SecurityRuleContext) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if ast.IsAwaitExpression(node) && containsDatabaseCall(tsx.Unreparse(node.Expression()), context) {
		return true
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
		return awaitsDatabaseCall(child, context)
	})
}

func containsDatabaseCall(node *ast.Node, context *model.SecurityRuleContext) bool {
	if ast.IsCallExpression(node) && isDatabaseCall(node, context) {
		return true
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
		return containsDatabaseCall(child, context)
	})
}

func typeLastName(typeNode *ast.Node) string {
	if typeNode == nil || !ast.IsTypeReferenceNode(typeNode) {
		return ""
	}
	name := typeNode.AsTypeReferenceNode().TypeName
	if ast.IsIdentifier(name) {
		return name.Text()
	}
	return name.AsQualifiedName().Right.Text()
}

func isDriverErrorClass(expression *ast.Node) bool {
	node := unwrap(expression)
	if ast.IsPropertyAccessExpression(node) {
		return driverErrorNames(node.Name().Text())
	}
	return ast.IsIdentifier(node) && driverErrorNames(node.Text())
}

func testedClass(condition *ast.Node, name string) *ast.Node {
	if ast.IsBinaryExpression(condition) {
		binary := condition.AsBinaryExpression()
		if binary.OperatorToken.Kind == ast.KindInstanceOfKeyword && nodeText(unwrap(binary.Left)) == name {
			return tsx.Unreparse(binary.Right)
		}
	}
	return nil
}

// Only a true conjunction or a false disjunction establishes both operands.
func collectNarrowing(expression *ast.Node, truth bool, conditions []*ast.Node) []*ast.Node {
	condition := unwrap(expression)
	if ast.IsPrefixUnaryExpression(condition) && condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		return collectNarrowing(condition.AsPrefixUnaryExpression().Operand, !truth, conditions)
	}
	if ast.IsBinaryExpression(condition) {
		binary := condition.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		switch operator {
		case ast.KindAmpersandAmpersandToken, ast.KindBarBarToken:
			if truth != (operator == ast.KindAmpersandAmpersandToken) {
				return conditions
			}
			conditions = collectNarrowing(binary.Left, truth, conditions)
			return collectNarrowing(binary.Right, truth, conditions)
		case ast.KindExclamationEqualsToken, ast.KindExclamationEqualsEqualsToken:
			truth = !truth
		}
	}
	if truth {
		conditions = append(conditions, condition)
	}
	return conditions
}

func enclosingConditions(node *ast.Node, name string) []*ast.Node {
	var conditions []*ast.Node
	for child, parent := node, tsx.Parent(node); parent != nil && !ast.IsFunctionLike(parent); child, parent = parent, tsx.Parent(parent) {
		switch parent.Kind {
		case ast.KindIfStatement:
			statement := parent.AsIfStatement()
			if child != tsx.Unreparse(statement.Expression) {
				conditions = collectNarrowing(statement.Expression, child == statement.ThenStatement, conditions)
			}
		case ast.KindConditionalExpression:
			conditional := parent.AsConditionalExpression()
			if child != tsx.Unreparse(conditional.Condition) {
				conditions = collectNarrowing(conditional.Condition, child == tsx.Unreparse(conditional.WhenTrue), conditions)
			}
		case ast.KindBinaryExpression:
			binary := parent.AsBinaryExpression()
			operator := binary.OperatorToken.Kind
			if (operator == ast.KindAmpersandAmpersandToken || operator == ast.KindBarBarToken) && child == tsx.Unreparse(binary.Right) {
				conditions = collectNarrowing(binary.Left, operator == ast.KindAmpersandAmpersandToken, conditions)
			}
		}
	}
	return slices.DeleteFunc(conditions, func(condition *ast.Node) bool {
		return !strings.Contains(nodeText(condition), name)
	})
}

// The error is mapped: a branch for a non-driver class (err instanceof ValidationError) or a known code.
func isHandledBranch(use *ast.Node, name string) bool {
	var fieldTest *jsre.Regexp
	return slices.ContainsFunc(enclosingConditions(use, name), func(condition *ast.Node) bool {
		if errorClass := testedClass(condition, name); errorClass != nil {
			return !isDriverErrorClass(errorClass) && nodeText(unwrap(errorClass)) != "Error"
		}
		if fieldTest == nil {
			fieldTest = jsre.MustCompile(`(?<![\w$])`+system.EscapeRegExp(name)+`\.(?:code|name)\b`, "")
		}
		return fieldTest.Test(nodeText(condition))
	})
}

func isNarrowedToDriverError(use *ast.Node, name string) bool {
	return slices.ContainsFunc(enclosingConditions(use, name), func(condition *ast.Node) bool {
		errorClass := testedClass(condition, name)
		return errorClass != nil && isDriverErrorClass(errorClass)
	})
}

type errorConfidence string

const (
	defaultConfidence    errorConfidence = "default"
	contextualConfidence errorConfidence = "contextual"
)

// How likely use (an identifier) holds a database error. Empty means undefined.
func databaseErrorConfidence(use *ast.Node, context *model.SecurityRuleContext) errorConfidence {
	declaration := errorValueDeclaration(use, context.Checker)
	if declaration == nil {
		return ""
	}
	annotatedName := typeLastName(securitybindings.TypeAnnotationOf(declaration))
	if isNarrowedToDriverError(use, use.Text()) || driverErrorNames(annotatedName) {
		return defaultConfidence
	}
	if isCatchVariable(declaration) {
		if awaitsDatabaseCall(tsx.Parent(tsx.Parent(declaration)).AsTryStatement().TryBlock, context) {
			return defaultConfidence
		}
		return ""
	}
	if !isErrorHandlerParameter(declaration) && !isHonoErrorParameter(declaration, context) {
		return ""
	}
	if projectUsesDatabase(context) {
		return contextualConfidence
	}
	return ""
}

// Receivers that name a database client. The wider pattern of isDatabaseCall also takes `manager` or `connection`,
// which a socket or state object can be.
var databaseClientName = jsre.MustCompile(`^(?:db|database|knex|pg|mysql2?|dataSource|entityManager)$|prisma|typeorm|sequelize|mongoose|drizzle|Repository$`, "i")

// A `githubRepository` or `apiRepository` answers from somewhere else.
var remoteRepositoryName = jsre.MustCompile(`(?:git|hub|lab|http|api|remote|docker|package|registry).*Repository$`, "i")

// `languageModel`, `viewModel` and `gitRepo` end like a data model or repository too, so these need a query method.
var maybeDatabaseName = jsre.MustCompile(`(?:Repo|Model)$`, "")

// queryMethods leaves out the `create`, `save` and `destroy` of ormMethods: any class can have those.
func queryMethods(name string) bool {
	return ormMethods(name) && name != "create" && name != "save" && name != "destroy"
}

// holdsProvenDatabaseError is the evidence that the error can be the driver's: a type test or annotation names a
// driver error class, or the try block that caught it awaits a call on a database client.
func holdsProvenDatabaseError(use *ast.Node, context *model.SecurityRuleContext) bool {
	declaration := errorValueDeclaration(use, context.Checker)
	if declaration == nil || isReplaced(use, declaration, context) {
		return false
	}
	named := typeLastName(securitybindings.TypeAnnotationOf(declaration))
	provenClass := driverErrorNames(named) && named != genericDriverErrorName
	for _, condition := range enclosingConditions(use, use.Text()) {
		errorClass := testedClass(condition, use.Text())
		switch {
		case errorClass == nil:
			// A test such as `isPublicError(err)` or `err.expose` may have picked the errors that are safe to send.
			return false
		case isDriverErrorClass(errorClass):
			provenClass = provenClass || nodeText(unwrap(errorClass)) != genericDriverErrorName || importsDriverError(errorClass, context)
		}
	}
	return provenClass || isCatchVariable(declaration) && awaitsClientCall(tsx.Parent(tsx.Parent(declaration)).AsTryStatement().TryBlock, context)
}

// genericDriverErrorName is also what applications call their own wrapper with a safe message.
const genericDriverErrorName = "DatabaseError"

func importsDriverError(errorClass *ast.Node, context *model.SecurityRuleContext) bool {
	binding := securitybindings.ImportedFrom(unwrap(errorClass), context.Checker)
	return binding != nil && databaseModulePattern.Test(binding.Module)
}

// isReplaced reports whether the handler assigns the error variable, as in `err = toPublicError(err)`.
func isReplaced(use, declaration *ast.Node, context *model.SecurityRuleContext) bool {
	scope := tsx.Parent(declaration)
	return slices.ContainsFunc(coresyntaxast.ReferencesOf(use, scope, context.Checker), func(reference *ast.Node) bool {
		return ast.IsAssignmentTarget(sharedmisc.OutermostExpression(reference))
	})
}

func awaitsClientCall(node *ast.Node, context *model.SecurityRuleContext) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if ast.IsAwaitExpression(node) {
		awaited := unwrap(node.Expression())
		if ast.IsCallExpression(awaited) && isClientCall(awaited, context) {
			return true
		}
	}
	if ast.IsTryStatement(node) {
		// An inner catch that does not throw keeps its errors from this one.
		inner := node.AsTryStatement()
		if inner.CatchClause != nil && !strings.Contains(nodeText(inner.CatchClause), "throw") {
			return awaitsClientCall(inner.CatchClause, context) || inner.FinallyBlock != nil && awaitsClientCall(inner.FinallyBlock, context)
		}
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return awaitsClientCall(child, context) })
}

func isClientCall(call *ast.Node, context *model.SecurityRuleContext) bool {
	names := chainNames(call.Expression())
	// `prisma.user.findMany().catch(() => [])` never rejects with the driver's error.
	if slices.Contains(names, "catch") {
		return false
	}
	if rootIdentifier := chainRootIdentifier(call.Expression()); rootIdentifier != nil {
		if binding := securitybindings.ImportedFrom(rootIdentifier, context.Checker); binding != nil && databaseModulePattern.Test(binding.Module) {
			return true
		}
	}
	if len(names) < 2 {
		return false
	}
	receivers, method := names[:len(names)-1], names[len(names)-1]
	return slices.ContainsFunc(receivers, func(name string) bool {
		return databaseClientName.Test(name) && !remoteRepositoryName.Test(name) || maybeDatabaseName.Test(name) && queryMethods(method)
	}) || startsWithUppercase.Test(names[0]) && queryMethods(method)
}

// err in a Hono app.onError((err, c) => ...) handler.
func isHonoErrorParameter(declaration *ast.Node, context *model.SecurityRuleContext) bool {
	if !ast.IsParameterDeclaration(declaration) {
		return false
	}
	handler := tsx.Parent(declaration)
	parameters := tsx.Parameters(handler)
	return len(parameters) != 0 && parameters[0] == declaration && IsHonoErrorHandler(handler, context)
}

// Workspace packages can use a driver declared at the root even when their own manifest omits it.
func projectUsesDatabase(context *model.SecurityRuleContext) bool {
	return secexposure.ProjectOrWorkspaceDeclares(context.FS(), context.File.FileName(), func(name string) bool {
		return databaseModulePattern.Test(name) || otherDatabaseDependencies(name)
	})
}

// The identifier whose .message a node reads, if it reads one.
func messageReadOwner(node *ast.Node) *ast.Node {
	if !ast.IsPropertyAccessExpression(node) || node.Name().Text() != "message" {
		return nil
	}
	owner := unwrap(node.Expression())
	if ast.IsIdentifier(owner) {
		return owner
	}
	return nil
}

// Identifiers that stand for the whole error value: the argument itself, a property, a spread, an item or ${err}.
func isWholeValue(identifier *ast.Node) bool {
	parent := tsx.Parent(identifier)
	if ast.IsCallExpression(parent) {
		return slices.ContainsFunc(tsx.Arguments(parent), func(value *ast.Node) bool {
			return tsx.Unreparse(value) == identifier
		}) && isResponseWriterCall(parent)
	}
	if ast.IsPropertyAssignment(parent) {
		return tsx.Unreparse(parent.Initializer()) == identifier
	}
	return ast.IsSpreadAssignment(parent) || ast.IsArrayLiteralExpression(parent) || ast.IsTemplateSpan(parent)
}

func isResponseWriterCall(call *ast.Node) bool {
	callee := unwrap(call.Expression())
	return ast.IsPropertyAccessExpression(callee) && bodyWriters(callee.Name().Text())
}

// err.message reads and whole err values in a response body. Calls other than stringifiers hide their arguments.
type databaseErrorUse struct {
	report     *ast.Node
	identifier *ast.Node
}

func findDatabaseErrorUses(expression *ast.Node, found []databaseErrorUse) []databaseErrorUse {
	node := unwrap(expression)
	if node == nil || ast.IsFunctionLike(node) {
		return found
	}
	if messageOwner := messageReadOwner(node); messageOwner != nil {
		return append(found, databaseErrorUse{report: node, identifier: messageOwner})
	}
	switch node.Kind {
	case ast.KindIdentifier:
		if isWholeValue(node) {
			found = append(found, databaseErrorUse{report: node, identifier: node})
		}
	case ast.KindCallExpression:
		found = findDatabaseErrorUses(node.Expression(), found)
		callee := nodeText(unwrap(node.Expression()))
		if callee == "String" || callee == "JSON.stringify" {
			for _, value := range tsx.Arguments(node) {
				found = findDatabaseErrorUses(value, found)
			}
		}
	case ast.KindConditionalExpression:
		conditional := node.AsConditionalExpression()
		found = findDatabaseErrorUses(conditional.WhenTrue, found)
		found = findDatabaseErrorUses(conditional.WhenFalse, found)
	case ast.KindShorthandPropertyAssignment:
		found = append(found, databaseErrorUse{report: node, identifier: node.Name()})
	default:
		tsx.ForEachChild(node, func(child *ast.Node) {
			found = findDatabaseErrorUses(child, found)
		})
	}
	return found
}

const serverExceptionName = "InternalServerErrorException"
const globalFilterReason = "A globally registered exception filter excludes InternalServerErrorException from its pass-through, so its message may be replaced before it reaches the client; confirm the filter hides it."

var globalFilterCache = rule.NewKey[bool]("R-sec-exposure-cors.globalFilterCache")

// !(exception instanceof InternalServerErrorException) inside a class that has a catch method.
func excludesServerException(node *ast.Node) bool {
	if ast.IsPrefixUnaryExpression(node) && node.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		operand := tsx.Unreparse(node.AsPrefixUnaryExpression().Operand)
		if ast.IsParenthesizedExpression(operand) {
			expression := tsx.Unreparse(operand.Expression())
			if ast.IsBinaryExpression(expression) && expression.AsBinaryExpression().OperatorToken.Kind == ast.KindInstanceOfKeyword &&
				nodeText(tsx.Unreparse(expression.AsBinaryExpression().Right)) == serverExceptionName {
				return true
			}
		}
	}
	return tsx.ForEachChildUntil(node, excludesServerException)
}

func filterClassNames(source *ast.SourceFile) []string {
	var names []string
	tsx.ForEachDescendant(source.AsNode(), func(node *ast.Node) {
		if ast.IsClassDeclaration(node) && node.Name() != nil && slices.ContainsFunc(node.Members(), func(member *ast.Node) bool {
			return ast.IsMethodDeclaration(member) && nodeText(member.Name()) == "catch"
		}) && excludesServerException(node) {
			names = append(names, node.Name().Text())
		}
	})
	return names
}

// Registered app-wide: app.useGlobalFilters(new Filter(...)) or { provide: APP_FILTER, useClass: Filter }.
func registeredGlobally(text, name string) bool {
	if !strings.Contains(text, name) {
		return false
	}
	escaped := system.EscapeRegExp(name)
	return jsre.MustCompile(`useGlobalFilters\([^;]*new\s+`+escaped+`(?![\w$])`, "").Test(text) ||
		jsre.MustCompile(`APP_FILTER[^}]*useClass:\s*`+escaped+`(?![\w$])`, "").Test(text)
}

var globalFilterRegistration = jsre.MustCompile(`useGlobalFilters|APP_FILTER`, "")

func hasGlobalServerErrorFilter(context *model.SecurityRuleContext) bool {
	return globalFilterCache.InProgram(context.Program, func() bool {
		var sources []*ast.SourceFile
		var names []string
		for _, source := range context.Program.TS.GetSourceFiles() {
			if !queryloopsguard.IsProjectSource(source) {
				continue
			}
			sources = append(sources, source)
			if strings.Contains(source.Text(), "catch") {
				names = append(names, filterClassNames(source)...)
			}
		}
		return len(names) > 0 && slices.ContainsFunc(sources, func(source *ast.SourceFile) bool {
			return globalFilterRegistration.Test(source.Text()) && slices.ContainsFunc(names, func(name string) bool {
				return registeredGlobally(source.Text(), name)
			})
		})
	})
}

func CheckDatabaseBody(body *ast.Node, context *model.SecurityRuleContext, throwsServerException bool) {
	if secexposure.UnderNonProductionGuard(body) {
		return
	}
	value := unwrap(body)
	var uses []databaseErrorUse
	if ast.IsIdentifier(value) {
		uses = []databaseErrorUse{{report: value, identifier: value}}
	} else {
		uses = findDatabaseErrorUses(value, nil)
	}
	for _, use := range uses {
		confidence := databaseErrorConfidence(use.identifier, context)
		if confidence == "" || isHandledBranch(use.report, use.identifier.Text()) || secexposure.UnderNonProductionGuard(use.report) {
			continue
		}
		reason := ""
		if confidence == contextualConfidence {
			reason = middlewareReason
		} else if throwsServerException && hasGlobalServerErrorFilter(context) {
			reason = globalFilterReason
		}
		var details *rule.Object
		if reason == "" && holdsProvenDatabaseError(use.identifier, context) && !underEnvironmentCondition(use.report) {
			details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.DatabaseErrorInResponse)
		}
		context.Report(use.report, databaseRuleId, databaseMessage, reason, details)
	}
}

// True unless res.status(...) / reply.code(...) in the chain sets a status that is not a literal 5xx.
func isServerErrorChain(receiver *ast.Node) bool {
	for node := receiver; node != nil && ast.IsCallExpression(node); {
		callee := unwrap(node.Expression())
		if ast.IsPropertyAccessExpression(callee) && (callee.Name().Text() == "status" || callee.Name().Text() == "code") {
			status := unwrap(astkit.Argument(node, 0))
			if status != nil && ast.IsNumericLiteral(status) {
				number, ok := jskit.ToNumber(status.Text())
				return ok && number >= serverErrorStatusMinimum
			}
			return status != nil && serverErrorStatusName.Test(nodeText(status))
		}
		outer := tsx.Unreparse(node.Expression())
		switch outer.Kind {
		case ast.KindPropertyAccessExpression, ast.KindElementAccessExpression, ast.KindCallExpression, ast.KindNonNullExpression, ast.KindParenthesizedExpression:
			node = unwrap(outer.Expression())
		default:
			return true
		}
	}
	return true
}

// IsServerErrorOrUnset keeps the database check for a literal 5xx or no status (the 200 default).
// A 4xx or a computed status is a mapped error.
func IsServerErrorOrUnset(status *ast.Node) bool {
	node := unwrap(status)
	if node == nil {
		return true
	}
	if ast.IsNumericLiteral(node) {
		number, ok := jskit.ToNumber(node.Text())
		return ok && number >= serverErrorStatusMinimum
	}
	if !ast.IsObjectLiteralExpression(node) {
		return false
	}
	if found := secexposure.LiteralsFindProperty(node, "status"); found != nil {
		return IsServerErrorOrUnset(found.Value)
	}
	return secexposure.IsFullyLiteral(node)
}

func nestServerExceptions(name string) bool {
	switch name {
	case serverExceptionName, "BadGatewayException", "ServiceUnavailableException", "GatewayTimeoutException", "NotImplementedException", "HttpVersionNotSupportedException":
		return true
	}
	return false
}

func checkNew(node *ast.Node, context *model.SecurityRuleContext) {
	callee := unwrap(node.Expression())
	body := astkit.Argument(node, 0)
	if !ast.IsIdentifier(callee) || body == nil {
		return
	}
	isResponse := callee.Text() == "Response"
	if !isResponse && !isNestException(node.Expression(), context) {
		return
	}
	CheckBody(body, context)
	if isResponse || callee.Text() == "HttpException" {
		if IsServerErrorOrUnset(astkit.Argument(node, 1)) {
			CheckDatabaseBody(body, context, false)
		}
	} else if nestServerExceptions(callee.Text()) {
		CheckDatabaseBody(body, context, callee.Text() == serverExceptionName)
	}
}

// ctx.body = { stack: err.stack }
func checkAssignment(node *ast.Node, context *model.SecurityRuleContext) {
	binary := node.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindEqualsToken {
		return
	}
	target := unwrap(binary.Left)
	if !ast.IsPropertyAccessExpression(target) || target.Name().Text() != "body" {
		return
	}
	if rootName, _ := secexposure.ChainRootName(target); rootName != "ctx" {
		return
	}
	body := tsx.Unreparse(binary.Right)
	CheckBody(body, context)
	CheckDatabaseBody(body, context, false)
}
