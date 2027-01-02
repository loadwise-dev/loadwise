package asyncasync

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const promiseReturnRuleID = "promise-return-escapes-catch"

var standardPromiseInterfaces = jskit.SetOf("Promise", "PromiseLike")

// hasAsteriskToken is `'asteriskToken' in node && node.asteriskToken`.
func hasAsteriskToken(function *ast.Node) bool {
	switch function.Kind {
	case ast.KindFunctionDeclaration:
		return function.AsFunctionDeclaration().AsteriskToken != nil
	case ast.KindFunctionExpression:
		return function.AsFunctionExpression().AsteriskToken != nil
	case ast.KindMethodDeclaration:
		return function.AsMethodDeclaration().AsteriskToken != nil
	}
	return false
}

func cleanupMethod(block *ast.Node) string {
	method := ""
	containsCall(block, func(call *ast.Node) bool {
		callee := skipOuterExpressions(call.Expression())
		name, ok := coresyntaxast.StaticMemberName(callee)
		if !ok {
			return false
		}
		switch name {
		case "release", "unlock", "close", "dispose", "end", "rm":
			method = name
		}
		return method != ""
	})
	return method
}

func usingCleanup(block, child, call *ast.Node, context *rule.Context) string {
	if block.SubtreeFacts()&ast.SubtreeContainsUsing == 0 {
		return ""
	}
	cleanup := ""
	for _, step := range tsx.Statements(block) {
		if step == child {
			break
		}
		if !ast.IsVariableStatement(step) {
			continue
		}
		list := step.AsVariableStatement().DeclarationList
		if ast.IsVarAwaitUsing(list) {
			return "await using"
		}
		if list.LoadFlags()&ast.NodeFlagsUsing != 0 && !context.Scan.ProofOnly(promiseReturnRuleID) &&
			callsScopedResource(call, list, context) {
			cleanup = "using"
		}
	}
	return cleanup
}

// A synchronous disposer runs before a suspended method resumes. A nearby
// resource alone says nothing about whether the returned call depends on it.
func callsScopedResource(call, list *ast.Node, context *rule.Context) bool {
	access, ok := coresyntaxast.MemberAccess(skipOuterExpressions(expressionOf(call)))
	if !ok || ast.IsOptionalChain(call) {
		return false
	}
	receiver := skipOuterExpressions(access.Receiver)
	if !ast.IsIdentifier(receiver) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(receiver)
	if symbol == nil || symbol.ValueDeclaration == nil || tsx.Parent(symbol.ValueDeclaration) != list {
		return false
	}
	signature := context.Checker.GetResolvedSignature(call)
	if signature == nil {
		return false
	}
	method := signature.Declaration()
	if method == nil || !ast.IsMethodDeclaration(method) || method.Body() == nil || !coresyntaxast.IsAsyncFunction(method) {
		return false
	}
	// Only count a later statement. In `await this.read()` the receiver is
	// accessed before suspension, and another method may just forward a promise.
	suspended := false
	for _, step := range tsx.Statements(method.Body()) {
		if suspended && usesResourceReceiver(step) {
			return true
		}
		if ast.IsReturnStatement(step) || ast.IsThrowStatement(step) {
			return false
		}
		if ast.IsExpressionStatement(step) && ast.IsAwaitExpression(skipOuterExpressions(expressionOf(step))) {
			suspended = true
		} else if !suspended && ast.IsVariableStatement(step) {
			declarations := step.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
			if len(declarations) == 1 && declarations[0].Initializer() != nil {
				suspended = ast.IsAwaitExpression(skipOuterExpressions(declarations[0].Initializer()))
			}
		}
	}
	return false
}

func usesResourceReceiver(node *ast.Node) bool {
	if ast.IsFunctionLike(node) || ast.IsClassLike(node) {
		return false
	}
	if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) {
		if skipOuterExpressions(expressionOf(node)).Kind == ast.KindThisKeyword {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, usesResourceReceiver)
}

// A catch that immediately throws the same error leaves rejection handling to the caller either way.
func onlyRethrowsCaughtError(clause *ast.Node) bool {
	handler := clause.AsCatchClause()
	binding := handler.VariableDeclaration
	if binding == nil || !ast.IsIdentifier(binding.Name()) {
		return false
	}
	statements := tsx.Statements(handler.Block)
	if len(statements) != 1 || !ast.IsThrowStatement(statements[0]) || statements[0].Expression() == nil {
		return false
	}
	thrown := skipOuterExpressions(expressionOf(statements[0]))
	return ast.IsIdentifier(thrown) && thrown.Text() == binding.Name().Text()
}

// A catch retains the existing rejection advice. Cleanup-only findings require
// a fresh call, since a returned identifier may already have settled.
func returnGuards(statement, value *ast.Node, context *rule.Context) (caught bool, cleanup string) {
	freshCall := ast.IsCallExpression(value)
	owner := tsx.FindAncestor(statement, ast.IsFunctionLike)
	if owner == nil || hasAsteriskToken(owner) || !coresyntaxast.IsAsyncFunction(owner) {
		return false, ""
	}
	scoped := false
	child := statement
	for parent := tsx.Parent(child); parent != owner; child, parent = parent, tsx.Parent(parent) {
		if ast.IsTryStatement(parent) {
			guard := parent.AsTryStatement()
			if child == guard.TryBlock && guard.CatchClause != nil && !onlyRethrowsCaughtError(guard.CatchClause) {
				caught = true
			}
			if freshCall && cleanup == "" && guard.FinallyBlock != nil && child != guard.FinallyBlock {
				cleanup = cleanupMethod(guard.FinallyBlock)
			}
		} else if freshCall && cleanup == "" && ast.IsBlock(parent) {
			cleanup = usingCleanup(parent, child, value, context)
			if cleanup == "using" {
				scoped = true
				cleanup = ""
			}
		}
	}
	// Existing catch and explicit cleanup advice takes precedence.
	if scoped && !caught && cleanup == "" {
		cleanup = "using"
	}
	return caught, cleanup
}

func guardingCatch(statement *ast.Node) *ast.Node {
	child := statement
	for parent := tsx.Parent(child); parent != nil && !ast.IsFunctionLike(parent); child, parent = parent, tsx.Parent(parent) {
		if parent.Kind == ast.KindTryStatement && child == parent.AsTryStatement().TryBlock &&
			parent.AsTryStatement().CatchClause != nil {
			return parent.AsTryStatement().CatchClause
		}
	}
	return nil
}

func containsCall(node *ast.Node, matches func(call *ast.Node) bool) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	return (node.Kind == ast.KindCallExpression && matches(node)) ||
		tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return containsCall(child, matches) })
}

// CatchRepeatsEscapedCall is catchRepeatsEscapedCall.
// `try { return withCache(load) } catch { return load() }`: the catch is a fallback that reruns the
// returned work, so awaiting would run that work a second time after it rejects.
func CatchRepeatsEscapedCall(statement *ast.Node) bool {
	if statement.Expression() == nil {
		return false
	}
	value := skipOuterExpressions(statement.Expression())
	guard := guardingCatch(statement)
	if guard == nil || value.Kind != ast.KindCallExpression {
		return false
	}
	sourceFile := ast.GetSourceFileOfNode(statement)
	repeatedCallees := map[string]bool{tsx.Text(sourceFile, expressionOf(value)): true}
	for _, argument := range astkit.Arguments(value) {
		if argument.Kind == ast.KindIdentifier {
			repeatedCallees[argument.Text()] = true
		}
	}
	return containsCall(guard.AsCatchClause().Block, func(call *ast.Node) bool {
		return repeatedCallees[tsx.Text(sourceFile, skipOuterExpressions(expressionOf(call)))]
	})
}

const explicitRejectionReason = "This line rejects on purpose and the catch has a `Promise.reject` of its own, so the caller is probably meant to receive this rejection as it is."

// `return Promise.reject(error)` rejects on purpose. It does no work that a catch could repeat.
func isExplicitRejection(value *ast.Node, context *rule.Context) bool {
	if value.Kind != ast.KindCallExpression {
		return false
	}
	access := skipOuterExpressions(expressionOf(value))
	if name, ok := coresyntaxast.StaticMemberName(access); !ok || name != "reject" {
		return false
	}
	receiver := skipOuterExpressions(expressionOf(access))
	return receiver.Kind == ast.KindIdentifier && receiver.Text() == "Promise" && isGlobalPromiseConstructor(receiver, context)
}

const downstreamRecoveryReason = "The following promise catch calls another operation. If the local catch recovers, adding await can skip that retry or fallback."

func switchAlwaysThrows(statement *ast.Node, tailThrows bool) bool {
	clauses := statement.AsSwitchStatement().CaseBlock.AsCaseBlock().Clauses.Nodes
	hasDefault := false
	for _, clause := range clauses {
		if clause.Kind == ast.KindDefaultClause {
			hasDefault = true
			break
		}
	}
	if !tailThrows && !hasDefault {
		return false
	}
	for index := len(clauses) - 1; index >= 0; index-- {
		if !statementsAlwaysThrow(tsx.Statements(clauses[index]), tailThrows) {
			return false
		}
		// Earlier cases can fall through into this case, which always throws.
		tailThrows = true
	}
	return true
}

// Only offer an edit through a downstream handler when the local catch provably rejects on every path.
func statementsAlwaysThrow(steps []*ast.Node, tailThrows bool) bool {
	for index := len(steps) - 1; index >= 0; index-- {
		step := steps[index]
		switch step.Kind {
		case ast.KindThrowStatement:
			tailThrows = true
		case ast.KindBlock:
			tailThrows = statementsAlwaysThrow(tsx.Statements(step), tailThrows)
		case ast.KindIfStatement:
			ifStatement := step.AsIfStatement()
			thenThrows := statementsAlwaysThrow([]*ast.Node{ifStatement.ThenStatement}, tailThrows)
			elseThrows := tailThrows
			if thenThrows && ifStatement.ElseStatement != nil {
				elseThrows = statementsAlwaysThrow([]*ast.Node{ifStatement.ElseStatement}, tailThrows)
			}
			tailThrows = thenThrows && elseThrows
		case ast.KindSwitchStatement:
			tailThrows = switchAlwaysThrows(step, tailThrows)
		case ast.KindExpressionStatement, ast.KindVariableStatement, ast.KindEmptyStatement:
		default:
			tailThrows = false
		}
	}
	return tailThrows
}

func mayRecoverLocally(statement *ast.Node) bool {
	child := statement
	for parent := tsx.Parent(child); parent != nil && !ast.IsFunctionLike(parent); child, parent = parent, tsx.Parent(parent) {
		if parent.Kind != ast.KindTryStatement {
			continue
		}
		tryStatement := parent.AsTryStatement()
		if tryStatement.FinallyBlock != nil {
			return true
		}
		if child != tryStatement.TryBlock || tryStatement.CatchClause == nil {
			continue
		}
		if !statementsAlwaysThrow(tsx.Statements(tryStatement.CatchClause.AsCatchClause().Block), false) {
			return true
		}
	}
	return false
}

// HasDownstreamRecovery is hasDownstreamRecovery.
// A recovering local catch can bypass the following handler regardless of which operation it calls.
func HasDownstreamRecovery(statement *ast.Node) bool {
	enclosing := coresyntaxast.EnclosingFunction(statement)
	if enclosing == nil {
		return false
	}
	handler := sharedmisc.OutermostExpression(enclosing)
	then := tsx.Parent(handler)
	if then == nil || then.Kind != ast.KindCallExpression || argumentAt(then, 0) != handler ||
		expressionOf(then).Kind != ast.KindPropertyAccessExpression || expressionOf(then).Name().Text() != "then" {
		return false
	}
	chain := sharedmisc.OutermostExpression(then)
	member := tsx.Parent(chain)
	if member == nil || member.Kind != ast.KindPropertyAccessExpression || expressionOf(member) != chain ||
		member.Name().Text() != "catch" {
		return false
	}
	catcher := tsx.Parent(member)
	if catcher == nil || catcher.Kind != ast.KindCallExpression || expressionOf(catcher) != member {
		return false
	}
	fallback := sharedmisc.UnwrapExpression(argumentAt(catcher, 0))
	if fallback == nil || !isArrowOrFunctionExpression(fallback) {
		return false
	}
	return containsCall(fallback.Body(), func(*ast.Node) bool { return true }) && mayRecoverLocally(statement)
}

func isStandardPromise(typ *checker.Type, context *rule.Context) bool {
	if typ.IsUnion() {
		for _, member := range typ.Types() {
			if !isStandardPromise(member, context) {
				return false
			}
		}
		return true
	}
	then := context.Checker.GetPropertyOfType(typ, "then")
	if then == nil {
		return false
	}
	for _, declaration := range then.Declarations {
		owner := tsx.Parent(declaration)
		if owner != nil && owner.Kind == ast.KindInterfaceDeclaration &&
			standardPromiseInterfaces[owner.Name().Text()] &&
			reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(declaration)) {
			return true
		}
	}
	return false
}

func callsResolver(call, parameter *ast.Node, context *rule.Context) bool {
	callee := skipOuterExpressions(expressionOf(call))
	name := parameter.Name()
	if callee.Kind != ast.KindIdentifier || name.Kind != ast.KindIdentifier || callee.Text() != name.Text() {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(callee)
	return symbol != nil && symbol.ValueDeclaration == parameter
}

// Even without a reject parameter, resolve can adopt another promise's rejection.
func isResolveOnlyNewPromise(value *ast.Node, context *rule.Context) bool {
	if value.Kind != ast.KindNewExpression || expressionOf(value).Kind != ast.KindIdentifier ||
		expressionOf(value).Text() != "Promise" {
		return false
	}
	first := argumentAt(value, 0)
	if first == nil {
		return false
	}
	executor := skipOuterExpressions(first)
	if !isArrowOrFunctionExpression(executor) {
		return false
	}
	parameters := tsx.Parameters(executor)
	if len(parameters) > 1 || (len(parameters) > 0 && parameters[0].AsParameterDeclaration().DotDotDotToken != nil) {
		return false
	}
	return !executorCanReject(executor.Body(), parameters, expressionOf(value), context)
}

func executorCanReject(body *ast.Node, parameters []*ast.Node, constructor *ast.Node, context *rule.Context) bool {
	settled := false
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if settled || ast.IsFunctionLike(node) {
			return false
		}
		if node.Kind == ast.KindThrowStatement {
			return true
		}
		if node.Kind == ast.KindCallExpression && len(parameters) == 1 && callsResolver(node, parameters[0], context) {
			argument := argumentAt(node, 0)
			if argument != nil && !isFulfilledPromise(skipOuterExpressions(argument), context) &&
				isStandardPromise(context.Checker.GetTypeAtLocation(argument), context) &&
				isGlobalPromiseConstructor(constructor, context) {
				return true
			}
			// Only a standalone, unconditional settlement makes later throws
			// and resolutions ineffective. Other branches remain independent.
			statement := tsx.Parent(sharedmisc.OutermostExpression(node))
			settled = ast.IsExpressionStatement(statement) && tsx.Parent(statement) == body
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(body)
}

// `const Promise = globalThis.Promise` or an ambient `declare var Promise: PromiseConstructor` still names the
// global constructor.
func isGlobalPromiseAlias(declaration *ast.Node) bool {
	if declaration.Kind != ast.KindVariableDeclaration {
		return false
	}
	if declaration.Initializer() != nil {
		initializer := skipOuterExpressions(declaration.Initializer())
		return initializer.Kind == ast.KindPropertyAccessExpression &&
			expressionOf(initializer).Kind == ast.KindIdentifier &&
			expressionOf(initializer).Text() == "globalThis" &&
			initializer.Name().Text() == "Promise"
	}
	sourceFile := ast.GetSourceFileOfNode(declaration)
	declaredType := tsx.DeclaredType(declaration)
	return sourceFile.IsDeclarationFile &&
		declaredType != nil &&
		declaredType.Kind == ast.KindTypeReference &&
		tsx.Text(sourceFile, declaredType.AsTypeReferenceNode().TypeName) == "PromiseConstructor"
}

// `Promise.resolve()` or `Promise.resolve('done')` is already fulfilled. Any other argument may be a
// promise that it adopts, rejection included, and a local `Promise` binding may resolve to anything.
func isFulfilledPromise(value *ast.Node, context *rule.Context) bool {
	if !ast.IsCallExpression(value) {
		return false
	}
	access, ok := coresyntaxast.MemberAccess(skipOuterExpressions(expressionOf(value)))
	if !ok || access.Name != "resolve" {
		return false
	}
	receiver := skipOuterExpressions(access.Receiver)
	if !ast.IsIdentifier(receiver) || receiver.Text() != "Promise" || !isGlobalPromiseConstructor(receiver, context) {
		return false
	}
	argument := sharedmisc.UnwrapExpression(argumentAt(value, 0))
	return argument == nil || ast.IsLiteralExpression(argument) ||
		argument.Kind == ast.KindTrueKeyword || argument.Kind == ast.KindFalseKeyword || argument.Kind == ast.KindNullKeyword
}

func isGlobalPromiseConstructor(receiver *ast.Node, context *rule.Context) bool {
	symbol := context.Checker.GetSymbolAtLocation(receiver)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if !reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(declaration)) &&
			!isGlobalPromiseAlias(declaration) {
			return false
		}
	}
	return true
}

// A reject parameter alone is insufficient. The executor must wire it to an
// error event, without settling the promise directly before the event fires.
func rejectsOnErrorEvent(value *ast.Node, context *rule.Context) bool {
	constructor := expressionOf(value)
	first := argumentAt(value, 0)
	if !ast.IsIdentifier(constructor) || constructor.Text() != "Promise" || first == nil ||
		!isGlobalPromiseConstructor(constructor, context) {
		return false
	}
	executor := skipOuterExpressions(first)
	if !isArrowOrFunctionExpression(executor) || hasAsteriskToken(executor) || !ast.IsBlock(executor.Body()) {
		return false
	}
	parameters := tsx.Parameters(executor)
	if len(parameters) != 2 || !ast.IsIdentifier(parameters[1].Name()) {
		return false
	}
	reject := parameters[1]
	connected := false
	for _, statement := range tsx.Statements(executor.Body()) {
		if ast.IsVariableStatement(statement) {
			continue
		}
		if !ast.IsExpressionStatement(statement) {
			return false
		}
		expression := skipOuterExpressions(statement.Expression())
		if ast.IsBinaryExpression(expression) {
			assignment := expression.AsBinaryExpression()
			if assignment.OperatorToken.Kind != ast.KindEqualsToken || !ast.IsPropertyAccessExpression(assignment.Left) {
				return false
			}
			if assignment.Left.Name().Text() == "onerror" {
				connected = forwardsEventToReject(assignment.Right, reject, context)
			}
			continue
		}
		if !coresyntaxast.IsMemberCall(expression) {
			return false
		}
		method := tsx.Unreparse(expression.Expression()).Name().Text()
		event := argumentAt(expression, 0)
		if (method == "on" || method == "once") && event != nil && ast.IsStringLiteralLike(event) && event.Text() == "error" {
			connected = connected || forwardsEventToReject(argumentAt(expression, 1), reject, context)
		}
	}
	return connected
}

func forwardsEventToReject(handler, reject *ast.Node, context *rule.Context) bool {
	if handler == nil {
		return false
	}
	if ast.IsIdentifier(handler) {
		symbol := context.Checker.GetSymbolAtLocation(handler)
		return symbol != nil && symbol.ValueDeclaration == reject
	}
	if !isArrowOrFunctionExpression(handler) || hasAsteriskToken(handler) {
		return false
	}
	body := handler.Body()
	if ast.IsBlock(body) {
		statements := tsx.Statements(body)
		if len(statements) != 1 || !ast.IsExpressionStatement(statements[0]) {
			return false
		}
		body = statements[0].Expression()
	}
	return ast.IsCallExpression(body) && callsResolver(body, reject, context)
}

// Unlike an arbitrary promise-returning helper, these platform operations
// expose failure through rejection, including network and JSON decode errors.
func escapingRejection(value, helper *ast.Node, context *rule.Context) bool {
	if ast.IsNewExpression(value) {
		return rejectsOnErrorEvent(value, context)
	}
	if ast.IsConditionalExpression(value) {
		choice := value.AsConditionalExpression()
		return escapingRejection(skipOuterExpressions(choice.WhenTrue), nil, context) &&
			escapingRejection(skipOuterExpressions(choice.WhenFalse), nil, context)
	}
	if !ast.IsCallExpression(value) || isExplicitRejection(value, context) {
		return false
	}
	callee := skipOuterExpressions(expressionOf(value))
	if callee.Kind == ast.KindImportKeyword || discardedRejection(value, helper, context) {
		return true
	}
	return nativeBodyJSON(value, callee, context)
}

// Only the platform Body.json contract establishes a rejection on invalid JSON.
func nativeBodyJSON(call, callee *ast.Node, context *rule.Context) bool {
	if name, ok := coresyntaxast.StaticMemberName(callee); !ok || name != "json" || context.Checker == nil || ast.IsOptionalChain(call) {
		return false
	}
	signature := context.Checker.GetResolvedSignature(call)
	if signature == nil || signature.Declaration() == nil {
		return false
	}
	owner := tsx.Parent(signature.Declaration())
	if owner == nil || !ast.IsInterfaceDeclaration(owner) || owner.Name() == nil || owner.Name().Text() != "Body" ||
		!reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(owner)) {
		return false
	}
	return nativeBodyReceiver(context.Checker.GetTypeAtLocation(expressionOf(callee)), context)
}

// A custom object can borrow Body["json"] without ever parsing a response.
func nativeBodyReceiver(typ *checker.Type, context *rule.Context) bool {
	if typ.IsUnion() {
		for _, member := range typ.Types() {
			if !nativeBodyReceiver(member, context) {
				return false
			}
		}
		return true
	}
	receiver := typ.Symbol()
	if receiver == nil || (receiver.Name != "Response" && receiver.Name != "Request" && receiver.Name != "Body") {
		return false
	}
	for _, declaration := range receiver.Declarations {
		if ast.IsInterfaceDeclaration(declaration) && reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(declaration)) {
			return true
		}
	}
	return false
}

const earlierFailureReason = "The catch reports a failed parse or decode of an earlier step, so awaiting here would report this operation's failure as that one."

var parseFailureWording = jsre.MustCompile(
	`\b(?:pars(?:e|ed|ing)|unparsable|decod(?:e|ed|ing)|deserializ\w*|malformed|invalid (?:json|yaml|xml|url))\b`, "i")

// catchNamesEarlierFailure reports a catch whose own words are about parsing, around a try that parses before it
// returns: `try { JSON.parse(body); return fetch(url) } catch { log('could not parse the body') }`.
func catchNamesEarlierFailure(statement *ast.Node) bool {
	guard := guardingCatch(statement)
	if guard == nil {
		return false
	}
	var namesParsing func(node *ast.Node) bool
	namesParsing = func(node *ast.Node) bool {
		switch node.Kind {
		case ast.KindStringLiteral, ast.KindNoSubstitutionTemplateLiteral,
			ast.KindTemplateHead, ast.KindTemplateMiddle, ast.KindTemplateTail:
			return parseFailureWording.Test(node.Text())
		}
		return tsx.ForEachChildUntil(node, namesParsing)
	}
	if !namesParsing(guard.AsCatchClause().Block) {
		return false
	}
	var parsesBefore func(node *ast.Node) bool
	parsesBefore = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) || node.Pos() >= statement.Pos() {
			return false
		}
		return isParsingStep(node) || tsx.ForEachChildUntil(node, parsesBefore)
	}
	return parsesBefore(tsx.Parent(guard).AsTryStatement().TryBlock)
}

func isParsingStep(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindNewExpression:
		callee := expressionOf(node)
		return ast.IsIdentifier(callee) && callee.Text() == "URL"
	case ast.KindCallExpression:
		callee := skipOuterExpressions(expressionOf(node))
		if ast.IsIdentifier(callee) {
			return callee.Text() == "atob" || callee.Text() == "decodeURIComponent" || strings.HasPrefix(callee.Text(), "parse")
		}
		name, ok := coresyntaxast.StaticMemberName(callee)
		return ok && name == "parse"
	}
	return false
}

// CheckPromiseReturnEscapesCatch is checkPromiseReturnEscapesCatch.
func CheckPromiseReturnEscapesCatch(statement *ast.Node, context *rule.Context) {
	if statement.Expression() == nil {
		return
	}
	value := skipOuterExpressions(statement.Expression())
	if value.Kind == ast.KindAwaitExpression {
		return
	}
	caught, cleanup := returnGuards(statement, value, context)
	if !caught && cleanup == "" {
		return
	}
	committed := caught && ast.IsIdentifier(value) && streamReturnedAfterCommit(statement, value, context)
	if context.Scan.ProofOnly(promiseReturnRuleID) && !committed && (!caught ||
		(!ast.IsCallExpression(value) && !ast.IsNewExpression(value) && !ast.IsConditionalExpression(value))) {
		return
	}
	if isResolveOnlyNewPromise(value, context) || isFulfilledPromise(value, context) {
		return
	}
	if !isStandardPromise(context.Checker.GetTypeAtLocation(value), context) {
		return
	}
	var helper *ast.Node
	handled := false
	if caught && ast.IsCallExpression(value) {
		helper = inspectableHelper(value, context)
		handled = helper != nil && containedByTryCatch(helper, context)
	}
	reason := ""
	if !caught || (handled && cleanup != "") {
		action := "The finally block can call `" + cleanup + "()`"
		if cleanup == "await using" || cleanup == "using" {
			action = "Disposal of the `" + cleanup + "` resource can start"
		}
		if cleanup != "release" && cleanup != "unlock" {
			reason = "Check whether this work depends on the resource and whether cleanup waits for pending operations."
		}
		context.Report(statement, promiseReturnRuleID,
			action+" before the returned promise settles. Use `return await` if the work needs the resource until it finishes.", reason, nil)
		return
	}
	if CatchRepeatsEscapedCall(statement) {
		reason = "The catch runs the same work again as a fallback, so letting this rejection escape is likely deliberate: awaiting it would run that work twice."
		if isExplicitRejection(value, context) {
			reason = explicitRejectionReason
		}
	} else if catchNamesEarlierFailure(statement) {
		reason = earlierFailureReason
	} else if HasDownstreamRecovery(statement) {
		reason = downstreamRecoveryReason
	} else if handled {
		reason = "The returned helper catches its own awaited failures. Check whether recovery itself can reject before changing the caller."
	}
	var details *rule.Object
	if reason == "" && (committed || escapingRejection(value, helper, context)) {
		details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.EscapedRejection)
	}
	if committed {
		context.Report(statement, promiseReturnRuleID,
			"The query runner can commit before its stream opens. A rejection then bypasses the rollback handler. Await stream creation before committing the transaction.", reason, details)
		return
	}
	context.Report(
		statement,
		promiseReturnRuleID,
		"A rejection from this returned promise bypasses the local catch because the try does not await it. Use `return await` inside the try if the catch should handle the rejection.",
		reason,
		details,
	)
}
