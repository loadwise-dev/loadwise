// Port of lib/performance/request/promise-schedulers.ts.
package requestwebhook

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormcartesian2"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestnode"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsources"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsql"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// mappingCallback returns nil where the TypeScript returns undefined.
func mappingCallback(input *ast.Node) *ast.Node {
	if !ast.IsCallExpression(input) ||
		!ast.IsPropertyAccessExpression(tsx.Unreparse(input.Expression())) ||
		tsx.Unreparse(input.Expression()).Name().Text() != "map" {
		return nil
	}
	arguments := tsx.Arguments(input)
	if len(arguments) == 0 {
		return nil
	}
	mapper := sharedmisc.UnwrapExpression(arguments[0])
	if mapper != nil && (ast.IsArrowFunction(mapper) || ast.IsFunctionExpression(mapper)) {
		return mapper
	}
	return nil
}

// isPromiseCall is the predicate `ts.isCallExpression(node) && hasPromiseType(checker.getTypeAtLocation(node), checker)`.
func isPromiseCall(node *ast.Node, typeChecker *checker.Checker) bool {
	return ast.IsCallExpression(node) && ormcartesian2.HasPromiseType(typeChecker.GetTypeAtLocation(node), typeChecker)
}

// isPromiseCallOrNew is the same predicate over calls and `new` expressions.
func isPromiseCallOrNew(node *ast.Node, typeChecker *checker.Checker) bool {
	return (ast.IsCallExpression(node) || ast.IsNewExpression(node)) &&
		ormcartesian2.HasPromiseType(typeChecker.GetTypeAtLocation(node), typeChecker)
}

func MappedTask(input *ast.Node, checkerAdapter *checker.Checker) *ast.Node {
	mapper := mappingCallback(input)
	if mapper == nil {
		return nil
	}
	var result *ast.Node
	if ast.IsBlock(mapper.Body()) {
		statements := tsx.Statements(mapper.Body())
		for _, statement := range statements[:max(len(statements)-1, 0)] {
			if !ast.IsVariableStatement(statement) ||
				requestsql.ContainsMatchingNode(statement, func(node *ast.Node) bool {
					return isPromiseCall(node, checkerAdapter)
				}, true) {
				return nil
			}
		}
		if len(statements) > 0 && ast.IsReturnStatement(statements[len(statements)-1]) {
			result = statements[len(statements)-1].Expression()
		}
	} else {
		result = mapper.Body()
	}
	task := sharedmisc.UnwrapExpression(result)
	if task != nil && ast.IsAwaitExpression(task) {
		task = sharedmisc.UnwrapExpression(task.Expression())
	}
	if task != nil && ast.IsCallExpression(task) {
		return task
	}
	return nil
}

// A queue with default options has no concurrency cap. Keep recognizing configurable limits
// when their values are supplied by the project, but exclude statically unlimited settings.
// argument is nil where the TypeScript passes undefined.
func hasConcurrencySetting(argument *ast.Node, key string, typeChecker *checker.Checker) bool {
	setting := sharedmisc.UnwrapExpression(argument)
	if setting == nil {
		return false
	}
	seen := map[*ast.Node]bool{}
	resolveAlias := func(value *ast.Node) *ast.Node {
		for ast.IsIdentifier(value) && !seen[value] {
			seen[value] = true
			source := requestsql.ConstSource(value, typeChecker)
			if source == nil {
				break
			}
			if ast.IsObjectLiteralExpression(source) && requestnode.MayWriteLimit(source, value, []string{key}, []string{key}, typeChecker) {
				break
			}
			value = source
		}
		return value
	}
	setting = resolveAlias(setting)
	if ast.IsObjectLiteralExpression(setting) {
		property, unknown := coresyntaxast.EffectiveProperty(setting, key, nil, 0)
		if unknown {
			return true
		}
		if property == nil {
			return false
		}
		if ast.IsShorthandPropertyAssignment(property) {
			setting = resolveAlias(property.Name())
		} else if ast.IsPropertyAssignment(property) {
			setting = resolveAlias(sharedmisc.UnwrapExpression(property.Initializer()))
		} else if ast.IsGetAccessorDeclaration(property) && property.Body() != nil && len(tsx.Statements(property.Body())) == 1 {
			statement := tsx.Statements(property.Body())[0]
			if !ast.IsReturnStatement(statement) || statement.Expression() == nil {
				return false
			}
			setting = resolveAlias(sharedmisc.UnwrapExpression(statement.Expression()))
		} else {
			return false
		}
	}
	return !coresyntaxast.IsUnshadowedGlobal(setting, "Infinity", typeChecker) &&
		!coresyntaxast.IsUnshadowedGlobal(setting, "undefined", typeChecker) &&
		setting.Kind != ast.KindNullKeyword &&
		!ast.IsVoidExpression(setting)
}

func SchedulesLimitedWork(task *ast.Node, input *ast.Node, checkerAdapter *checker.Checker) bool {
	callee := sharedmisc.UnwrapExpression(task.Expression())
	var member *ast.Node
	if ast.IsPropertyAccessExpression(callee) {
		member = callee
	}
	receiver := callee
	if member != nil {
		receiver = sharedmisc.UnwrapExpression(member.Expression())
	}
	if !ast.IsIdentifier(receiver) {
		return false
	}
	// A new limiter for every map callback cannot bound work across items.
	mapper := mappingCallback(input)
	var declaration *ast.Node
	if symbol := requestsql.ValueSymbol(receiver, checkerAdapter); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if mapper == nil ||
		declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		!ast.IsIdentifier(declaration.Name()) ||
		tsx.FindAncestor(declaration, func(node *ast.Node) bool { return node == mapper }) != nil {
		return false
	}
	origin := requestsql.ConstSource(receiver, checkerAdapter)
	if origin == nil || (!ast.IsCallExpression(origin) && !ast.IsNewExpression(origin)) {
		return false
	}
	binding := securitybindings.ImportedFrom(tsx.Unreparse(origin.Expression()), checkerAdapter)
	arguments := tsx.Arguments(task)
	var work *ast.Node
	if len(arguments) > 0 {
		work = tsx.Unreparse(arguments[0])
	}
	if binding == nil || work == nil || (!ast.IsArrowFunction(work) && !ast.IsFunctionExpression(work) && !ast.IsIdentifier(work)) {
		return false
	}
	if binding.Exported == nil || (*binding.Exported != "default" && *binding.Exported != "*") {
		return false
	}
	memberName := ""
	if member != nil {
		memberName = member.Name().Text()
	}
	optionKey := ""
	if binding.Module == "bottleneck" && member != nil && memberName == "schedule" {
		optionKey = "maxConcurrent"
	} else if (binding.Module == "p-limit" && member == nil) || (binding.Module == "p-queue" && member != nil && memberName == "add") {
		optionKey = "concurrency"
	}
	var settingArgument *ast.Node
	if originArguments := tsx.Arguments(origin); len(originArguments) > 0 {
		settingArgument = originArguments[0]
	}
	if optionKey == "" || !hasConcurrencySetting(settingArgument, optionKey, checkerAdapter) {
		return false
	}
	for _, argument := range arguments[1:] {
		if requestsql.ContainsMatchingNode(argument, func(node *ast.Node) bool {
			return isPromiseCallOrNew(node, checkerAdapter)
		}, true) {
			return false
		}
	}
	return true
}

// semaphoreReceiver returns nil where the TypeScript returns undefined; method is 'acquire' or 'release'.
func semaphoreReceiver(expression *ast.Node, method string) *ast.Node {
	if !ast.IsCallExpression(expression) || len(tsx.Arguments(expression)) != 0 {
		return nil
	}
	member := tsx.Unreparse(expression.Expression())
	if ast.IsPropertyAccessExpression(member) && member.Name().Text() == method && ast.IsIdentifier(tsx.Unreparse(member.Expression())) {
		return tsx.Unreparse(member.Expression())
	}
	return nil
}

// A synchronous diagnostic followed by a rethrow does not add another asynchronous task.
func isSynchronousRethrow(clause *ast.Node, typeChecker *checker.Checker) bool {
	var binding *ast.Node
	if declaration := clause.AsCatchClause().VariableDeclaration; declaration != nil {
		binding = declaration.Name()
	}
	statements := tsx.Statements(clause.AsCatchClause().Block)
	var last *ast.Node
	if len(statements) > 0 {
		last = statements[len(statements)-1]
	}
	if binding == nil || !ast.IsIdentifier(binding) || last == nil || !ast.IsThrowStatement(last) || last.Expression() == nil {
		return false
	}
	rethrown := sharedmisc.UnwrapExpression(last.Expression())
	if !ast.IsIdentifier(rethrown) {
		return false
	}
	caught := requestsql.ValueSymbol(binding, typeChecker)
	if caught == nil || requestsql.ValueSymbol(rethrown, typeChecker) != caught {
		return false
	}
	for _, statement := range statements[:len(statements)-1] {
		if !ast.IsExpressionStatement(statement) || !isConsoleDiagnostic(statement.Expression(), binding, typeChecker) {
			return false
		}
	}
	return true
}

func isConsoleDiagnostic(expression *ast.Node, caught *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(expression) || expression.AsCallExpression().QuestionDotToken != nil {
		return false
	}
	member := tsx.Unreparse(expression.Expression())
	if !ast.IsPropertyAccessExpression(member) ||
		member.AsPropertyAccessExpression().QuestionDotToken != nil ||
		(member.Name().Text() != "error" && member.Name().Text() != "warn") ||
		!coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(member.Expression()), "console", typeChecker) {
		return false
	}
	for _, argument := range tsx.Arguments(expression) {
		value := sharedmisc.UnwrapExpression(argument)
		if value == nil ||
			!(ast.IsStringLiteralLike(value) ||
				(ast.IsIdentifier(value) && requestsql.ValueSymbol(value, typeChecker) == requestsql.ValueSymbol(caught, typeChecker))) {
			return false
		}
	}
	return true
}

// SemaphoreCoverage is the TypeScript union false | 'try' | 'mapper': the empty string stands for false.
type SemaphoreCoverage string

const (
	SemaphoreCoverageNone   SemaphoreCoverage = ""
	SemaphoreCoverageTry    SemaphoreCoverage = "try"
	SemaphoreCoverageMapper SemaphoreCoverage = "mapper"
)

var semaphoreCapacityLiteral = jsre.MustCompile(`^[1-9][0-9_]*$`, "")

func SharedSemaphoreCoverage(input *ast.Node, checkerAdapter *checker.Checker) SemaphoreCoverage {
	if !ast.IsCallExpression(input) || !ast.IsPropertyAccessExpression(tsx.Unreparse(input.Expression())) {
		return SemaphoreCoverageNone
	}
	mapper := mappingCallback(input)
	if mapper == nil || !coresyntaxast.IsAsyncFunction(mapper) {
		return SemaphoreCoverageNone
	}
	for _, parameter := range tsx.Parameters(mapper) {
		if parameter.Initializer() != nil || !ast.IsIdentifier(parameter.Name()) {
			return SemaphoreCoverageNone
		}
	}
	if !ast.IsBlock(mapper.Body()) || len(tsx.Statements(mapper.Body())) != 1 {
		return SemaphoreCoverageNone
	}
	guard := tsx.Statements(mapper.Body())[0]
	if !ast.IsTryStatement(guard) {
		return SemaphoreCoverageNone
	}
	tryStatement := guard.AsTryStatement()
	if tryStatement.FinallyBlock == nil || len(tsx.Statements(tryStatement.FinallyBlock)) != 1 {
		return SemaphoreCoverageNone
	}
	var acquire *ast.Node
	if tryStatements := tsx.Statements(tryStatement.TryBlock); len(tryStatements) > 0 {
		acquire = tryStatements[0]
	}
	release := tsx.Statements(tryStatement.FinallyBlock)[0]
	if acquire == nil || !ast.IsExpressionStatement(acquire) || !ast.IsAwaitExpression(acquire.Expression()) {
		return SemaphoreCoverageNone
	}
	if !ast.IsExpressionStatement(release) {
		return SemaphoreCoverageNone
	}
	semaphore := semaphoreReceiver(acquire.Expression().Expression(), "acquire")
	released := semaphoreReceiver(release.Expression(), "release")
	if semaphore == nil || released == nil {
		return SemaphoreCoverageNone
	}
	if !checkerAdapter.IsArrayType(checkerAdapter.GetTypeAtLocation(tsx.Unreparse(input.Expression()).Expression())) {
		return SemaphoreCoverageNone
	}
	binding := requestsql.ValueSymbol(semaphore, checkerAdapter)
	var declaration *ast.Node
	if binding != nil {
		declaration = binding.ValueDeclaration
	}
	if declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		!ast.IsIdentifier(declaration.Name()) ||
		tsx.FindAncestor(declaration, func(node *ast.Node) bool { return node == mapper }) != nil ||
		requestsql.ValueSymbol(released, checkerAdapter) != binding {
		return SemaphoreCoverageNone
	}
	origin := requestsql.ConstSource(semaphore, checkerAdapter)
	if origin == nil || !ast.IsNewExpression(origin) {
		return SemaphoreCoverageNone
	}
	imported := securitybindings.ImportedFrom(tsx.Unreparse(origin.Expression()), checkerAdapter)
	if imported == nil || imported.Module != "async-sema" || imported.Exported == nil || *imported.Exported != "Sema" {
		return SemaphoreCoverageNone
	}
	var capacity *ast.Node
	if originArguments := tsx.Arguments(origin); len(originArguments) > 0 {
		capacity = sharedmisc.UnwrapExpression(originArguments[0])
	}
	limit := capacity
	if capacity != nil && ast.IsIdentifier(capacity) {
		limit = requestsql.ConstSource(capacity, checkerAdapter)
	}
	if limit == nil || !ast.IsNumericLiteral(limit) || !semaphoreCapacityLiteral.Test(nodeText(limit)) {
		return SemaphoreCoverageNone
	}
	// Returning or launching an unawaited promise releases the permit before its work settles.
	if requestsql.ContainsMatchingNode(tryStatement.TryBlock, func(node *ast.Node) bool {
		return (ast.IsCallExpression(node) || ast.IsNewExpression(node)) &&
			!ast.IsAwaitExpression(tsx.Parent(node)) &&
			ormcartesian2.HasPromiseType(checkerAdapter.GetTypeAtLocation(node), checkerAdapter)
	}, true) {
		return SemaphoreCoverageNone
	}
	// Extra uses can release another permit, replace a method, or leak the receiver outside the proof.
	references, _ := sharedmisc.IdentifiersByName(ast.GetSourceFileOfNode(semaphore).AsNode()).Get(semaphore.Text())
	for _, reference := range references {
		if reference != semaphore &&
			reference != released &&
			reference != declaration.Name() &&
			requestsql.ValueSymbol(reference, checkerAdapter) == binding {
			return SemaphoreCoverageNone
		}
	}
	if tryStatement.CatchClause != nil && !isSynchronousRethrow(tryStatement.CatchClause, checkerAdapter) {
		return SemaphoreCoverageTry
	}
	return SemaphoreCoverageMapper
}

var nonMutatingListMembers = map[string]bool{
	"length":   true,
	"map":      true,
	"filter":   true,
	"forEach":  true,
	"some":     true,
	"every":    true,
	"find":     true,
	"includes": true,
	"indexOf":  true,
	"join":     true,
}

func isExported(declaration *ast.Node) bool {
	statement := tsx.Parent(tsx.Parent(declaration))
	if !ast.IsVariableStatement(statement) || statement.Modifiers() == nil {
		return false
	}
	for _, modifier := range statement.Modifiers().Nodes {
		if modifier.Kind == ast.KindExportKeyword {
			return true
		}
	}
	return false
}

// A private const list of a few literal entries that is only read, so a loop over it has a fixed trip count.
func isSmallReadOnlyLiteralList(list *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(list)
	if !ast.IsIdentifier(value) {
		return false
	}
	source := requestsql.ConstSource(value, typeChecker)
	binding := requestsql.ValueSymbol(value, typeChecker)
	var declaration *ast.Node
	if binding != nil {
		declaration = binding.ValueDeclaration
	}
	if source == nil ||
		!ast.IsArrayLiteralExpression(source) ||
		len(source.Elements()) > collections.SmallLiteralLimit {
		return false
	}
	for _, element := range source.Elements() {
		if ast.IsSpreadElement(element) {
			return false
		}
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || isExported(declaration) {
		return false
	}
	references, _ := sharedmisc.IdentifiersByName(ast.GetSourceFileOfNode(value).AsNode()).Get(value.Text())
	for _, reference := range references {
		if reference == declaration.Name() || requestsql.ValueSymbol(reference, typeChecker) != binding {
			continue
		}
		parent := tsx.Parent(reference)
		if ast.IsForOfStatement(parent) {
			if tsx.Unreparse(parent.Expression()) != reference {
				return false
			}
			continue
		}
		if !(ast.IsPropertyAccessExpression(parent) &&
			tsx.Unreparse(parent.Expression()) == reference &&
			nonMutatingListMembers[parent.Name().Text()] &&
			!ast.IsAssignmentTarget(parent)) {
			return false
		}
	}
	return true
}

func isCountUp(incrementor *ast.Node, counter *ast.Node) bool {
	step := sharedmisc.UnwrapExpression(incrementor)
	if step == nil {
		return false
	}
	if ast.IsPostfixUnaryExpression(step) {
		postfix := step.AsPostfixUnaryExpression()
		return postfix.Operator == ast.KindPlusPlusToken && ast.IsIdentifier(postfix.Operand) && postfix.Operand.Text() == counter.Text()
	}
	if ast.IsPrefixUnaryExpression(step) {
		prefix := step.AsPrefixUnaryExpression()
		return prefix.Operator == ast.KindPlusPlusToken && ast.IsIdentifier(prefix.Operand) && prefix.Operand.Text() == counter.Text()
	}
	if !ast.IsBinaryExpression(step) {
		return false
	}
	binary := step.AsBinaryExpression()
	return binary.OperatorToken.Kind == ast.KindPlusEqualsToken &&
		ast.IsIdentifier(binary.Left) &&
		binary.Left.Text() == counter.Text() &&
		ast.IsNumericLiteral(binary.Right) &&
		binary.Right.Text() == "1"
}

func writesCounter(body *ast.Node, counter *ast.Node, typeChecker *checker.Checker) bool {
	symbol := requestsql.ValueSymbol(counter, typeChecker)
	return requestsql.ContainsMatchingNode(body, func(node *ast.Node) bool {
		if !ast.IsIdentifier(node) || node.Text() != counter.Text() || requestsql.ValueSymbol(node, typeChecker) != symbol {
			return false
		}
		if ast.IsAssignmentTarget(node) {
			return true
		}
		parent := tsx.Parent(node)
		if ast.IsPrefixUnaryExpression(parent) {
			operator := parent.AsPrefixUnaryExpression().Operator
			return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
		}
		if ast.IsPostfixUnaryExpression(parent) {
			operator := parent.AsPostfixUnaryExpression().Operator
			return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
		}
		return false
	}, true)
}

// `for (let i = 0; i < Math.min(limit, items.length); i++)` starts at most `limit` workers. Taking the
// minimum of two collection sizes bounds nothing, so one operand must not be a size read.
func isCappedCountLoop(loop *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsForStatement(loop) {
		return false
	}
	forStatement := loop.AsForStatement()
	if forStatement.Condition == nil || forStatement.Initializer == nil || !ast.IsVariableDeclarationList(forStatement.Initializer) {
		return false
	}
	declarations := forStatement.Initializer.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 || !ast.IsIdentifier(declarations[0].Name()) {
		return false
	}
	counterDeclaration := declarations[0]
	start := counterDeclaration.Initializer()
	if start == nil || !ast.IsNumericLiteral(start) || start.Text() != "0" {
		return false
	}
	condition := sharedmisc.UnwrapExpression(forStatement.Condition)
	if !ast.IsBinaryExpression(condition) ||
		condition.AsBinaryExpression().OperatorToken.Kind != ast.KindLessThanToken ||
		!ast.IsIdentifier(condition.AsBinaryExpression().Left) ||
		condition.AsBinaryExpression().Left.Text() != counterDeclaration.Name().Text() {
		return false
	}
	cap := sharedmisc.UnwrapExpression(condition.AsBinaryExpression().Right)
	if !ast.IsCallExpression(cap) || !requestsql.IsGlobalMethodCall(cap, "Math", "min", typeChecker) {
		return false
	}
	hasUncappedOperand := false
	for _, argument := range tsx.Arguments(cap) {
		if !ast.IsSpreadElement(argument) && !isSizeRead(argument, typeChecker, 0) && !isRequestDerived(argument, typeChecker) {
			hasUncappedOperand = true
			break
		}
	}
	return hasUncappedOperand &&
		isCountUp(forStatement.Incrementor, counterDeclaration.Name()) &&
		!writesCounter(forStatement.Statement, counterDeclaration.Name(), typeChecker)
}

// A request-controlled operand, such as `req.query.limit`, is as unbounded as the collection it is meant to cap.
func isRequestDerived(argument *ast.Node, typeChecker *checker.Checker) bool {
	return requestsql.ContainsMatchingNode(sharedmisc.UnwrapExpression(argument), func(node *ast.Node) bool {
		return ast.IsPropertyAccessExpression(node) && requestsources.IsRequestPayload(node, typeChecker)
	}, true)
}

var sizeProperties = map[string]bool{"length": true, "size": true}

const maxAliasDepth = 8

// A collection size read directly or through a chain of const aliases, as in `const count = other.length`.
// Anything mentioning a size, such as `other.length * 2`, scales with that collection and caps nothing.
func isSizeRead(argument *ast.Node, typeChecker *checker.Checker, depth int) bool {
	value := sharedmisc.UnwrapExpression(argument)
	if requestsql.ContainsMatchingNode(value, func(node *ast.Node) bool {
		return ast.IsPropertyAccessExpression(node) && sizeProperties[node.Name().Text()]
	}, true) {
		return true
	}
	if !ast.IsIdentifier(value) || depth >= maxAliasDepth {
		return false
	}
	var declaration *ast.Node
	if symbol := requestsql.ValueSymbol(value, typeChecker); symbol != nil && len(symbol.Declarations) > 0 {
		declaration = symbol.Declarations[0]
	}
	if declaration != nil && ast.IsBindingElement(declaration) {
		property := declaration.AsBindingElement().PropertyName
		if property == nil {
			property = declaration.Name()
		}
		if ast.IsIdentifier(property) && sizeProperties[property.Text()] {
			return true
		}
	}
	source := requestsql.ConstSource(value, typeChecker)
	return source != nil && isSizeRead(source, typeChecker, depth+1)
}

func isBoundedLoop(loop *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsForOfStatement(loop) {
		return loop.AsForInOrOfStatement().AwaitModifier == nil && isSmallReadOnlyLiteralList(loop.Expression(), typeChecker)
	}
	return isCappedCountLoop(loop, typeChecker)
}

// Whether every append to `batch` runs at most a fixed number of times per loop with a proven trip
// count, such as one worker per entry of a short private list or one runner up to a concurrency cap.
func IsLoopBoundedBatch(batch *ast.Node, checkerAdapter *checker.Checker) bool {
	source := requestsql.ConstSource(batch, checkerAdapter)
	binding := requestsql.ValueSymbol(batch, checkerAdapter)
	var declaration *ast.Node
	if binding != nil {
		declaration = binding.ValueDeclaration
	}
	if source == nil ||
		!ast.IsArrayLiteralExpression(source) ||
		len(source.Elements()) > 0 ||
		declaration == nil ||
		!ast.IsVariableDeclaration(declaration) {
		return false
	}
	scope := tsx.Parent(tsx.Parent(tsx.Parent(declaration)))
	if !ast.IsBlock(scope) {
		return false
	}
	references, _ := sharedmisc.IdentifiersByName(scope).Get(batch.Text())
	appended := []*ast.Node{}
	for _, reference := range references {
		if reference == declaration.Name() || reference == batch || requestsql.ValueSymbol(reference, checkerAdapter) != binding {
			continue
		}
		// The batch handed to Promise.all is found among the references, so only pushes are expected here.
		if !isPromiseAllArgument(reference, checkerAdapter) {
			appended = append(appended, reference)
		}
	}
	if len(appended) == 0 {
		return false
	}
	for _, reference := range appended {
		if !isPushInBoundedLoop(reference, scope, checkerAdapter) {
			return false
		}
	}
	return true
}

func isPromiseAllArgument(reference *ast.Node, typeChecker *checker.Checker) bool {
	call := tsx.Parent(reference)
	return ast.IsCallExpression(call) &&
		isArgumentOf(call, reference) &&
		requestsql.IsGlobalMethodCall(call, "Promise", "all", typeChecker)
}

func isPushInBoundedLoop(reference *ast.Node, scope *ast.Node, typeChecker *checker.Checker) bool {
	member := tsx.Parent(reference)
	if !ast.IsPropertyAccessExpression(member) || tsx.Unreparse(member.Expression()) != reference || member.Name().Text() != "push" {
		return false
	}
	call := tsx.Parent(member)
	if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != member || !ast.IsExpressionStatement(tsx.Parent(call)) {
		return false
	}
	for _, argument := range tsx.Arguments(call) {
		if ast.IsSpreadElement(argument) {
			return false
		}
	}
	owner := tsx.Parent(tsx.Parent(call))
	// A push straight in the declaring block has no loop of its own; climbing past it would find a loop
	// that encloses the declaration and repeats with a fresh batch rather than bounding this one.
	for owner != scope && (ast.IsBlock(owner) || ast.IsIfStatement(owner) || ast.IsTryStatement(owner)) {
		owner = tsx.Parent(owner)
	}
	if owner == scope || !isBoundedLoop(owner, typeChecker) {
		return false
	}
	// Any further loop between this one and the declaring block repeats the whole bounded loop.
	for outer := tsx.Parent(owner); outer != scope; outer = tsx.Parent(outer) {
		if outer == nil || ast.IsFunctionLike(outer) || isLoopNode(outer) {
			return false
		}
	}
	return true
}

func isLoopNode(node *ast.Node) bool {
	return ast.IsForStatement(node) ||
		ast.IsForOfStatement(node) ||
		ast.IsForInStatement(node) ||
		ast.IsWhileStatement(node) ||
		ast.IsDoStatement(node)
}

// A const that is only ever measured, so its transforms keep the bound of the literal they start from. Returns nil
// where the TypeScript returns undefined.
func IsOnlyMeasured(identifier *ast.Node, checkerAdapter *checker.Checker) *ast.Node {
	source := requestsql.ConstSource(identifier, checkerAdapter)
	binding := requestsql.ValueSymbol(identifier, checkerAdapter)
	var declaration *ast.Node
	if binding != nil {
		declaration = binding.ValueDeclaration
	}
	if source == nil || declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	references, _ := sharedmisc.IdentifiersByName(ast.GetSourceFileOfNode(identifier).AsNode()).Get(identifier.Text())
	for _, reference := range references {
		if reference == declaration.Name() || reference == identifier || requestsql.ValueSymbol(reference, checkerAdapter) != binding {
			continue
		}
		parent := tsx.Parent(reference)
		if !(ast.IsPropertyAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == reference && parent.Name().Text() == "length") {
			return nil
		}
	}
	return source
}
