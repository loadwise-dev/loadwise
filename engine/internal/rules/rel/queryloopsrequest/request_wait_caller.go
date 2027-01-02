package queryloopsrequest

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A shared helper has a server caller when that caller waits for it and
// requires a private environment value that the helper uses in the request.
func awaitedByServerCaller(call *ast.Node, context *rule.Context) bool {
	if context.File.Identifiers["process"] == "" || sharedmisc.HasUseClientDirective(context.File) ||
		!explicitRemoteURL(tsx.Arguments(call)[0], context) {
		return false
	}
	helper := coresyntaxast.EnclosingFunction(call)
	if helper == nil || !ast.IsFunctionDeclaration(helper) || helper.Name() == nil || coresyntaxast.IsGeneratorFunction(helper) ||
		!coresyntaxast.IsAsyncFunction(helper) || !consumesLocalResponse(call, helper, context) {
		return false
	}
	references := coresyntaxast.ReferencesOf(helper.Name(), context.File.AsNode(), context.Checker)
	// A call can resolve to the declaration's symbol after its binding has been replaced.
	for _, reference := range references {
		if ast.IsAssignmentTarget(sharedmisc.OutermostExpression(reference)) {
			return false
		}
	}
	parameters := tsx.Parameters(helper)
	for _, reference := range references {
		invocation := tsx.Parent(reference)
		if !ast.IsCallExpression(invocation) || invocation.Expression() != reference ||
			!ast.IsAwaitExpression(tsx.Parent(invocation)) || coresyntaxast.EnclosingFunction(invocation) == helper {
			continue
		}
		for index, argument := range tsx.Arguments(invocation) {
			if index >= len(parameters) || ast.IsSpreadElement(argument) {
				break
			}
			name := parameters[index].Name()
			if ast.IsIdentifier(name) && ast.IsIdentifier(argument) && requiredServerArgument(invocation, argument, context) &&
				len(coresyntaxast.ReferencesOf(name, call, context.Checker)) > 0 && !skipsRequestWithRequiredArgument(helper, name, invocation, call, context) {
				return true
			}
		}
	}
	return false
}

// The caller excludes falsy arguments. Check the leading guard before any
// reassignment can invalidate that knowledge.
func skipsRequestWithRequiredArgument(helper, name, invocation, call *ast.Node, context *rule.Context) bool {
	statements := tsx.Statements(helper.Body())
	if len(statements) == 0 {
		return false
	}
	if !ast.IsIfStatement(statements[0]) {
		return statements[0].End() <= call.Pos() && endsBeforeRequest(statements[0])
	}
	branch := statements[0].AsIfStatement()
	condition := sharedmisc.UnwrapExpression(branch.Expression)
	chosen, skipped := branch.ThenStatement, branch.ElseStatement
	if ast.IsPrefixUnaryExpression(condition) && condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		condition = sharedmisc.UnwrapExpression(condition.AsPrefixUnaryExpression().Operand)
		chosen, skipped = skipped, chosen
	}
	condition = guardArgument(condition, helper, invocation, name, context)
	if coresyntaxast.StaticFalsy(condition, context.Checker) {
		chosen, skipped = skipped, chosen
	} else if !coresyntaxast.StaticTruthy(condition, context.Checker) &&
		(!ast.IsIdentifier(condition) || sharedmisc.SymbolOf(condition, context.Checker) != sharedmisc.SymbolOf(name, context.Checker) ||
			laterParameterWrites(name, helper, invocation, context)) {
		return false
	}
	if skipped != nil && skipped.Pos() <= call.Pos() && call.End() <= skipped.End() {
		return true
	}
	return chosen != nil && statements[0].End() <= call.Pos() && endsBeforeRequest(chosen)
}

// Defaults run before the first statement. A supplied literal bypasses a
// parameter's own default, but a destructuring pattern can still run defaults.
func laterParameterWrites(name, helper, invocation *ast.Node, context *rule.Context) bool {
	arguments := tsx.Arguments(invocation)
	parameters := tsx.Parameters(helper)
	for index, parameter := range parameters {
		if parameter.Pos() < name.End() {
			continue
		}
		scope, skip := parameterWriteScope(parameter, parameters, arguments, index, context.Checker)
		if skip {
			continue
		}
		for _, reference := range coresyntaxast.ReferencesOf(name, scope, context.Checker) {
			if ast.IsAssignmentTarget(sharedmisc.OutermostExpression(reference)) {
				return true
			}
		}
	}
	return false
}

func parameterWriteScope(parameter *ast.Node, parameters, arguments []*ast.Node, index int, checker *checker.Checker) (*ast.Node, bool) {
	if !ast.IsIdentifier(parameter.Name()) {
		return parameter, false
	}
	scope := sharedmisc.UnwrapExpression(parameter.Initializer())
	if scope == nil || (index == len(parameters)-1 && ast.IsFunctionLike(scope)) {
		return nil, true
	}
	if index < len(arguments) && !slices.ContainsFunc(arguments[:index+1], ast.IsSpreadElement) {
		value := optionalConfig(arguments[index], checker)
		if value != nil && (coresyntaxast.StaticTruthy(value, checker) || coresyntaxast.StaticFalsy(value, checker)) {
			return nil, true
		}
	}
	return scope, false
}

// A later default can change an earlier parameter before the body runs.
// Only substitute the final parameter and only at a known argument position.
func guardArgument(condition, helper, invocation, required *ast.Node, context *rule.Context) *ast.Node {
	if !ast.IsIdentifier(condition) {
		return condition
	}
	parameters := tsx.Parameters(helper)
	index := len(parameters) - 1
	parameter := parameters[index]
	if parameter.Name() == required || parameter.Initializer() == nil || !ast.IsIdentifier(parameter.Name()) {
		return condition
	}
	if symbol := sharedmisc.SymbolOf(condition, context.Checker); symbol == nil || symbol != sharedmisc.SymbolOf(parameter.Name(), context.Checker) {
		return condition
	}
	arguments := tsx.Arguments(invocation)
	if slices.ContainsFunc(arguments, ast.IsSpreadElement) {
		return condition
	}
	if index < len(arguments) {
		if supplied := optionalConfig(arguments[index], context.Checker); supplied != nil {
			return supplied
		}
	}
	return parameter.Initializer()
}

func endsBeforeRequest(statement *ast.Node) bool {
	if ast.IsBlock(statement) {
		return slices.ContainsFunc(tsx.Statements(statement), endsBeforeRequest)
	}
	if ast.IsTryStatement(statement) {
		attempt := statement.AsTryStatement()
		if attempt.FinallyBlock != nil && endsBeforeRequest(attempt.FinallyBlock) {
			return true
		}
		// A normally completing finally preserves an earlier return or throw.
		return endsBeforeRequest(attempt.TryBlock) &&
			(attempt.CatchClause == nil || endsBeforeRequest(attempt.CatchClause.AsCatchClause().Block))
	}
	return ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement)
}

func exitsImmediately(exit *ast.Node) bool {
	if ast.IsBlock(exit) && len(tsx.Statements(exit)) == 1 {
		exit = tsx.Statements(exit)[0]
	}
	return ast.IsReturnStatement(exit) || ast.IsThrowStatement(exit)
}

func consumesLocalResponse(call, helper *ast.Node, context *rule.Context) bool {
	wait := tsx.Parent(call)
	if !ast.IsAwaitExpression(wait) || !ast.IsVariableDeclaration(tsx.Parent(wait)) {
		return false
	}
	uses := constUses(tsx.Parent(wait), context.Checker)
	if len(uses) != 1 {
		return false
	}
	read, method := methodCallOn(uses[0])
	return (method == "json" || method == "text") && ast.IsAwaitExpression(tsx.Parent(read)) &&
		coresyntaxast.EnclosingFunction(read) == helper
}

// A missing credential must stop the caller before it invokes the helper.
// An optional setting with a browser fallback does not establish the runtime.
func requiredServerArgument(invocation, argument *ast.Node, context *rule.Context) bool {
	// The guard can make a later conditional or short-circuited call unreachable.
	wait := tsx.Parent(invocation)
	statement := tsx.Parent(wait)
	if ast.IsBinaryExpression(statement) {
		assignment := statement.AsBinaryExpression()
		if assignment.OperatorToken.Kind != ast.KindEqualsToken || assignment.Right != wait ||
			!ast.IsIdentifier(assignment.Left) || !ast.IsExpressionStatement(tsx.Parent(statement)) {
			return false
		}
		statement = tsx.Parent(statement)
	}
	if ast.IsVariableDeclaration(statement) && statement.Initializer() == wait {
		statement = tsx.Parent(tsx.Parent(statement))
		if !ast.IsVariableStatement(statement) {
			return false
		}
	} else if !ast.IsReturnStatement(statement) && !ast.IsExpressionStatement(statement) {
		return false
	}
	if !ast.IsBlock(tsx.Parent(statement)) ||
		coresyntaxast.EnclosingFunction(statement) != coresyntaxast.EnclosingFunction(invocation) {
		return false
	}
	statements := tsx.Statements(tsx.Parent(statement))
	index := slices.Index(statements, statement)
	if index <= 0 || !ast.IsIfStatement(statements[index-1]) {
		return false
	}
	guard := statements[index-1].AsIfStatement()
	if guard.ElseStatement != nil {
		return false
	}
	condition := sharedmisc.UnwrapExpression(guard.Expression)
	if !ast.IsPrefixUnaryExpression(condition) || condition.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken {
		return false
	}
	checked := sharedmisc.UnwrapExpression(condition.AsPrefixUnaryExpression().Operand)
	if !ast.IsIdentifier(checked) || sharedmisc.SymbolOf(checked, context.Checker) != sharedmisc.SymbolOf(argument, context.Checker) {
		return false
	}
	if !exitsImmediately(guard.ThenStatement) {
		return false
	}
	return privateEnvironmentValue(sharedmisc.ConstInitializer(argument, context.Checker), context)
}

func privateEnvironmentValue(value *ast.Node, context *rule.Context) bool {
	if value == nil {
		return false
	}
	if ast.IsCallExpression(value) && isMethodCall(value) && len(tsx.Arguments(value)) == 0 {
		method := tsx.Unreparse(value.Expression())
		if method.Name().Text() != "trim" {
			return false
		}
		value = sharedmisc.UnwrapExpression(method.Expression())
	}
	if ast.IsBinaryExpression(value) {
		fallback := value.AsBinaryExpression()
		if fallback.OperatorToken.Kind != ast.KindQuestionQuestionToken || !ast.IsStringLiteralLike(fallback.Right) || fallback.Right.Text() != "" {
			return false
		}
		value = sharedmisc.UnwrapExpression(fallback.Left)
	}
	return privateVariable(value) && ast.IsPropertyAccessExpression(value.Expression()) &&
		coresyntaxast.IsUnshadowedGlobal(value.Expression().Expression(), "process", context.Checker)
}
