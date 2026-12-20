package swallowed

import (
	"regexp"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Port of lib/reliability/swallowed-rejections.ts: the `.catch(() => {})` half of the swallowed-error rule.

var (
	resourceReleaseMethods = map[string]bool{"cancel": true, "close": true, "destroy": true, "release": true, "disconnect": true}
	// Streams, sockets and handles whose release only frees the resource. `subscription.cancel()` or `order.close()`
	// can be a business operation whose failure matters, so other receivers stay reported.
	resourceTypes = map[string]bool{
		"ReadableStream": true, "ReadableStreamDefaultReader": true, "ReadableStreamBYOBReader": true, "WritableStream": true,
		"WritableStreamDefaultWriter": true, "Readable": true, "Writable": true, "Duplex": true, "Transform": true,
		"Socket": true, "WebSocket": true, "FileHandle": true, "PoolClient": true,
	}
	resourceReceiverName   = regexp.MustCompile(`(?i)(?:reader|writer|stream|socket|filehandle)$`)
	finalizerName          = regexp.MustCompile(`^(?:cleanup|dispose|unlink|rm|close)$`)
	pendingFieldComment    = regexp.MustCompile(`(?i)\bsuppress unhandled rejection\b`)
	timeoutName            = regexp.MustCompile(`(?i)timeout`)
	settlementFunctionName = regexp.MustCompile(`(?i)settl`)
)

const (
	settlementReason         = "The caller checks whether its promise settled before a timeout. Verify that rejection should count as settlement."
	documentedCatchReason    = "The enclosing catch documents a fallback. Verify that it also applies to this explicitly discarded task."
	cancelledAnimationReason = "A cancelled animation can reject its completion promise. Check whether the completion handler can also fail."
	cleanupPromiseReason     = "This observes a cleanup promise. Verify whether a failure should be logged or propagated."
	detachedTaskReason       = "This detached task logs its own failure. Verify that the caller does not depend on its result."
)

// isPromiseTypeNode mirrors isPromiseTypeNode.
func isPromiseTypeNode(typeNode *ast.Node) bool {
	if typeNode == nil || typeNode.Kind != ast.KindTypeReference {
		return false
	}
	typeName := typeNode.AsTypeReferenceNode().TypeName
	return typeName.Kind == ast.KindIdentifier && (typeName.Text() == "Promise" || typeName.Text() == "PromiseLike")
}

// declaresPromiseParameter mirrors declaresPromiseParameter.
func declaresPromiseParameter(node *ast.Node, name string) bool {
	if !ast.IsFunctionLike(node) {
		return false
	}
	for _, parameter := range parametersOf(node) {
		if isIdentifierNamed(parameter.Name(), name) && isPromiseTypeNode(declaredType(parameter)) {
			return true
		}
	}
	return false
}

// isPromiseTypedName mirrors isPromiseTypedName.
func isPromiseTypedName(name string, scopeNode *ast.Node) bool {
	for current := scopeNode; current != nil; current = parentOf(current) {
		if ast.IsFunctionLike(current) {
			for _, parameter := range parametersOf(current) {
				if isIdentifierNamed(parameter.Name(), name) {
					return isPromiseTypeNode(declaredType(parameter))
				}
			}
		}
		if !isBlockOrSourceFile(current) {
			continue
		}
		for _, statement := range statementsOf(current) {
			if statement.Kind != ast.KindVariableStatement {
				continue
			}
			for _, declaration := range declarationsOf(statement) {
				if !isIdentifierNamed(declaration.Name(), name) {
					continue
				}
				initializer := unreparse(declaration.Initializer())
				return isPromiseTypeNode(declaredType(declaration)) || (initializer != nil && isPromiseReceiver(initializer, false))
			}
		}
	}
	return false
}

// isRejectionHandler mirrors isRejectionHandler.
func isRejectionHandler(context *rule.Context, receiver *ast.Node) bool {
	if isPromiseReceiver(receiver, true) {
		return true
	}
	if context.Checker == nil {
		return false
	}
	receiverType := context.Checker.GetTypeAtLocation(receiver)
	if context.Checker.GetPropertyOfType(receiverType, "then") == nil {
		return false
	}
	awaited := context.Checker.LoadwiseGetAwaitedType(receiverType)
	return awaited != nil && awaited != receiverType
}

// isPromiseReceiver mirrors isPromiseReceiver; lookup is its allowLookup argument.
func isPromiseReceiver(expression *ast.Node, lookup bool) bool {
	receiver := withoutWrappers(expression)
	if receiver.Kind == ast.KindNewExpression && isIdentifierNamed(receiver.Expression(), "Promise") {
		return true
	}
	if receiver.Kind == ast.KindCallExpression {
		callee := withoutWrappers(receiver.Expression())
		if callee.Kind == ast.KindPropertyAccessExpression {
			if isIdentifierNamed(withoutWrappers(callee.Expression()), "Promise") {
				return true
			}
			switch callee.Name().Text() {
			case "then", "catch", "finally":
				return true
			}
		}
		if isIdentifierNamed(callee, "fetch") {
			return true
		}
	}
	if lookup && receiver.Kind == ast.KindIdentifier {
		return isPromiseTypedName(receiver.Text(), receiver)
	}
	return false
}

// promiseSwallowKind mirrors promiseSwallowKind: "empty", "logs" or "" for neither.
func promiseSwallowKind(context *rule.Context, body *ast.Node) string {
	if body.Kind != ast.KindBlock {
		if hasLeadingComments(context, body.Pos()) || hasTrailingComments(context, body.Pos()) || hasTrailingComments(context, body.End()) {
			return ""
		}
		expression := withoutWrappers(body)
		call := expression
		if expression.Kind == ast.KindAwaitExpression {
			call = withoutWrappers(expression.Expression())
		}
		if call.Kind == ast.KindCallExpression && isLoggingCall(call) && !javaScriptMatch(fallbackWording, messageText(call)) {
			return "logs"
		}
		return ""
	}
	if hasComment(context, body) {
		return ""
	}
	statements := statementsOf(body)
	if len(statements) == 0 {
		return "empty"
	}
	if everyStatement(statements, isLoggingCall) && !logExplainsFallback(statements) {
		return "logs"
	}
	return ""
}

// returnsCatchResult mirrors returnsCatchResult.
func returnsCatchResult(call *ast.Node) bool {
	parent := parentOf(outermostExpression(call))
	owner := parent
	if parent.Kind == ast.KindAwaitExpression {
		owner = parentOf(outermostExpression(parent))
	}
	return owner.Kind == ast.KindReturnStatement || owner.Kind == ast.KindArrowFunction
}

// guardsMissingResult mirrors guardsMissingResult: an empty or log-only block resolves to undefined, and the next
// guard handles precisely that result.
func guardsMissingResult(call *ast.Node) bool {
	awaited := parentOf(outermostExpression(call))
	if awaited.Kind != ast.KindAwaitExpression {
		return false
	}
	declaration := parentOf(outermostExpression(awaited))
	if declaration.Kind != ast.KindVariableDeclaration || declaration.Name().Kind != ast.KindIdentifier {
		return false
	}
	list := parentOf(declaration)
	if list.Kind != ast.KindVariableDeclarationList || len(list.AsVariableDeclarationList().Declarations.Nodes) != 1 ||
		parentOf(list).Kind != ast.KindVariableStatement {
		return false
	}
	guard := nextStatement(parentOf(list))
	if !isKind(guard, ast.KindIfStatement) {
		return false
	}
	condition := withoutWrappers(unreparse(guard.AsIfStatement().Expression))
	if condition.Kind != ast.KindPrefixUnaryExpression || condition.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken {
		return false
	}
	target := withoutWrappers(condition.AsPrefixUnaryExpression().Operand)
	return target.Kind == ast.KindIdentifier && target.Text() == declaration.Name().Text() &&
		reportsFailure(guard.AsIfStatement().ThenStatement)
}

// forwardsOriginalPromise mirrors forwardsOriginalPromise: attaching a no-op rejection observer does not change the
// original promise, so the next statement must still hand that very promise to the caller.
func forwardsOriginalPromise(context *rule.Context, call *ast.Node, receiver *ast.Node) bool {
	if context.Checker == nil || receiver.Kind != ast.KindIdentifier {
		return false
	}
	statement := parentOf(outermostExpression(call))
	if statement.Kind != ast.KindExpressionStatement {
		return false
	}
	next := nextStatement(statement)
	if next == nil {
		return false
	}
	returned := next
	if next.Kind == ast.KindTryStatement && next.AsTryStatement().CatchClause == nil {
		returned = elementAt(statementsOf(next.AsTryStatement().TryBlock), 0)
	}
	if returned == nil || returned.Kind != ast.KindReturnStatement || unreparse(returned.Expression()) == nil {
		return false
	}
	binding := context.Checker.GetSymbolAtLocation(receiver)
	if binding == nil {
		return false
	}
	samePromise := func(node *ast.Node) bool {
		return node.Kind == ast.KindIdentifier && context.Checker.GetSymbolAtLocation(node) == binding
	}
	returnedExpression := unreparse(returned.Expression())
	value := returnedExpression
	if returnedExpression.Kind == ast.KindAwaitExpression {
		value = returnedExpression.Expression()
	}
	if samePromise(value) {
		return true
	}
	if value.Kind != ast.KindCallExpression || value.Expression().Kind != ast.KindPropertyAccessExpression ||
		value.Expression().Name().Text() != "race" || !isUnshadowedGlobal(context.Checker, value.Expression().Expression(), "Promise") {
		return false
	}
	candidates := elementAt(argumentsOf(value), 0)
	if candidates == nil || candidates.Kind != ast.KindArrayLiteralExpression {
		return false
	}
	for _, element := range candidates.AsArrayLiteralExpression().Elements.Nodes {
		if samePromise(element) {
			return true
		}
	}
	return false
}

// rejectedAnimation mirrors rejectedAnimation.
func rejectedAnimation(context *rule.Context, receiver *ast.Node) bool {
	if receiver.Kind != ast.KindCallExpression || receiver.Expression().Kind != ast.KindPropertyAccessExpression ||
		receiver.Expression().Name().Text() != "then" {
		return false
	}
	completed := receiver.Expression().Expression()
	if completed.Kind != ast.KindPropertyAccessExpression || completed.Name().Text() != "finished" {
		return false
	}
	animation := completed.Expression()
	if symbol := context.Checker.GetTypeAtLocation(animation).Symbol(); symbol != nil && symbol.Name == "Animation" {
		return true
	}
	var initial *ast.Node
	if binding := context.Checker.GetSymbolAtLocation(animation); binding != nil && binding.ValueDeclaration != nil &&
		binding.ValueDeclaration.Kind == ast.KindVariableDeclaration {
		initial = unreparse(binding.ValueDeclaration.Initializer())
	}
	return initial != nil && initial.Kind == ast.KindCallExpression &&
		initial.Expression().Kind == ast.KindPropertyAccessExpression && initial.Expression().Name().Text() == "animate"
}

// checksSettlement mirrors checksSettlement.
func checksSettlement(context *rule.Context, call *ast.Node, receiver *ast.Node) bool {
	if receiver.Kind != ast.KindIdentifier {
		return false
	}
	limit := parentOf(call)
	if limit.Kind != ast.KindCallExpression || elementAt(argumentsOf(limit), 0) != call ||
		parentOf(limit).Kind != ast.KindAwaitExpression || !javaScriptMatch(timeoutName, lastName(calleeNames(limit))) {
		return false
	}
	statement := parentOf(parentOf(limit))
	block := parentOf(statement)
	if statement.Kind != ast.KindExpressionStatement || !isKind(block, ast.KindBlock) ||
		!isKind(parentOf(block), ast.KindTryStatement) || parentOf(block).AsTryStatement().TryBlock != block {
		return false
	}
	statements := statementsOf(block)
	if len(statements) != 2 || statements[0] != statement {
		return false
	}
	success := statements[1]
	var failure []*ast.Node
	if catchClause := parentOf(block).AsTryStatement().CatchClause; catchClause != nil {
		failure = statementsOf(catchClause.AsCatchClause().Block)
	}
	owner := enclosingFunction(call)
	return owner != nil && declaresPromiseParameter(owner, receiver.Text()) && owner.Name() != nil &&
		javaScriptMatch(settlementFunctionName, context.NodeText(owner.Name())) &&
		success.Kind == ast.KindReturnStatement && returnsKeyword(success, ast.KindTrueKeyword) &&
		len(failure) == 1 && failure[0].Kind == ast.KindReturnStatement && returnsKeyword(failure[0], ast.KindFalseKeyword)
}

// returnsKeyword is `statement.expression?.kind === kind` for a return statement.
func returnsKeyword(statement *ast.Node, kind ast.Kind) bool {
	expression := unreparse(statement.Expression())
	return expression != nil && expression.Kind == kind
}

// rejectionContext mirrors rejectionContext: the contextualReason of a finding, "" where TypeScript returns undefined.
func rejectionContext(context *rule.Context, call *ast.Node, receiver *ast.Node) string {
	if context.Checker == nil {
		return ""
	}
	if checksSettlement(context, call, receiver) {
		return settlementReason
	}
	discard := parentOf(outermostExpression(call))
	if discard.Kind == ast.KindVoidExpression {
		block := parentOf(parentOf(discard))
		if isKind(block, ast.KindBlock) && isKind(parentOf(block), ast.KindTryStatement) {
			tryStatement := parentOf(block).AsTryStatement()
			if tryStatement.TryBlock == block && tryStatement.CatchClause != nil &&
				len(statementsOf(tryStatement.CatchClause.AsCatchClause().Block)) == 0 &&
				hasComment(context, tryStatement.CatchClause.AsCatchClause().Block) {
				return documentedCatchReason
			}
		}
		if rejectedAnimation(context, receiver) {
			return cancelledAnimationReason
		}
	}
	if discard.Kind != ast.KindExpressionStatement || receiver.Kind != ast.KindCallExpression ||
		receiver.Expression().Kind != ast.KindPropertyAccessExpression || receiver.Expression().Name().Text() != "resolve" ||
		!isUnshadowedGlobal(context.Checker, receiver.Expression().Expression(), "Promise") {
		return ""
	}
	cleanup := elementAt(argumentsOf(receiver), 0)
	if cleanup != nil && cleanup.Kind == ast.KindCallExpression && len(argumentsOf(cleanup)) == 0 &&
		cleanupMethods[lastName(calleeNames(cleanup))] {
		return cleanupPromiseReason
	}
	return ""
}

// observesPendingField mirrors observesPendingField.
func observesPendingField(context *rule.Context, call *ast.Node, receiver *ast.Node) bool {
	if context.Checker == nil || !isKind(parentOf(outermostExpression(call)), ast.KindExpressionStatement) {
		return false
	}
	if receiver.Kind != ast.KindPropertyAccessExpression || receiver.Expression().Kind != ast.KindThisKeyword ||
		receiver.Name().Kind != ast.KindIdentifier {
		return false
	}
	owner := ast.FindAncestor(call, ast.IsClassLike)
	if owner == nil {
		return false
	}
	// call.getFullText().slice(0, call.getLeadingTriviaWidth())
	leadingTrivia := context.Text[call.Pos():context.Start(call)]
	if !javaScriptMatch(pendingFieldComment, leadingTrivia) {
		return false
	}
	for _, reference := range referencesOf(context.Checker, receiver.Name(), owner) {
		parent := parentOf(reference)
		if parent.Kind == ast.KindPropertyAccessExpression && parent.Expression().Kind == ast.KindThisKeyword &&
			isKind(parentOf(outermostExpression(parent)), ast.KindAwaitExpression) {
			return true
		}
	}
	return false
}

// finalizerCleanup mirrors finalizerCleanup.
func finalizerCleanup(call *ast.Node, receiver *ast.Node) bool {
	if receiver.Kind != ast.KindCallExpression || !javaScriptMatch(finalizerName, lastName(calleeNames(receiver))) {
		return false
	}
	callback := parentOf(outermostExpression(call))
	if callback.Kind != ast.KindArrowFunction {
		return false
	}
	finalizer := parentOf(callback)
	return finalizer.Kind == ast.KindCallExpression && elementAt(argumentsOf(finalizer), 0) == callback &&
		finalizer.Expression().Kind == ast.KindPropertyAccessExpression && finalizer.Expression().Name().Text() == "finally"
}

// observesRejection mirrors observesRejection: a terminal background task has no success continuation, so it needs an
// explicit discard or a timer callback and a logger that actually receives the rejection.
func observesRejection(context *rule.Context, call *ast.Node, receiver *ast.Node, callback *ast.Node) bool {
	if !logsRejection(callback) {
		return false
	}
	parent := parentOf(outermostExpression(call))
	statement := parent
	if parent.Kind == ast.KindVoidExpression {
		statement = parentOf(outermostExpression(parent))
	}
	if statement.Kind != ast.KindExpressionStatement {
		return false
	}
	body := parentOf(statement)
	if !isKind(body, ast.KindBlock) || last(statementsOf(body)) != statement {
		return false
	}
	owner := parentOf(body)
	if !ast.IsFunctionLike(owner) {
		return false
	}
	if parent.Kind == ast.KindVoidExpression {
		return true
	}
	// Observing a caller-supplied promise leaves the original rejection visible to the caller.
	ownerType := declaredType(owner)
	if len(statementsOf(body)) == 1 && receiver.Kind == ast.KindIdentifier && ownerType != nil && ownerType.Kind == ast.KindVoidKeyword {
		return declaresPromiseParameter(owner, receiver.Text())
	}
	timer := parentOf(owner)
	return context.Checker != nil && isKind(timer, ast.KindCallExpression) && elementAt(argumentsOf(timer), 0) == owner &&
		isUnshadowedGlobal(context.Checker, timer.Expression(), "setTimeout")
}

// rejectionLogger is what logsRejection and logsRejectionInContext share: the callback's error parameter and the
// logger call its concise body is, or nil where either is missing.
func rejectionLogger(callback *ast.Node) (errorName *ast.Node, logger *ast.Node) {
	parameters := parametersOf(callback)
	if len(parameters) == 0 {
		return nil, nil
	}
	errorName = parameters[0].Name()
	if errorName.Kind != ast.KindIdentifier || callback.Body().Kind == ast.KindBlock {
		return nil, nil
	}
	logger = withoutWrappers(callback.Body())
	if logger.Kind != ast.KindCallExpression {
		return nil, nil
	}
	return errorName, logger
}

// logsRejection mirrors logsRejection.
func logsRejection(callback *ast.Node) bool {
	errorName, logger := rejectionLogger(callback)
	if logger == nil {
		return false
	}
	for _, argument := range argumentsOf(logger) {
		value := argument
		if argument.Kind == ast.KindPropertyAccessExpression && argument.Name().Text() == "stack" {
			value = argument.Expression()
		}
		if value.Kind == ast.KindIdentifier && value.Text() == errorName.Text() {
			return true
		}
	}
	return false
}

// logsRejectionInContext mirrors logsRejectionInContext: `logger.error('failed', { err })` hands the rejection to the
// logger inside a context object.
func logsRejectionInContext(callback *ast.Node) bool {
	errorName, logger := rejectionLogger(callback)
	if logger == nil {
		return false
	}
	for _, argument := range argumentsOf(logger) {
		if argument.Kind != ast.KindObjectLiteralExpression {
			continue
		}
		for _, property := range argument.AsObjectLiteralExpression().Properties.Nodes {
			if property.Kind == ast.KindShorthandPropertyAssignment && property.Name().Text() == errorName.Text() {
				return true
			}
			if property.Kind == ast.KindPropertyAssignment && isKind(unreparse(property.Initializer()), ast.KindIdentifier) &&
				unreparse(property.Initializer()).Text() == errorName.Text() {
				return true
			}
		}
	}
	return false
}

// detachedTaskLogsFailure mirrors detachedTaskLogsFailure: a detached task (not awaited, not returned) that logs its own
// rejection is the usual shape of secondary bookkeeping, but only the author knows whether the caller needs its
// result.
func detachedTaskLogsFailure(call *ast.Node, callback *ast.Node) bool {
	if !logsRejection(callback) && !logsRejectionInContext(callback) {
		return false
	}
	statement := parentOf(outermostExpression(call))
	return statement.Kind == ast.KindExpressionStatement && enclosingFunction(statement) != nil
}

// isResourceReceiver mirrors isResourceReceiver.
func isResourceReceiver(context *rule.Context, receiver *ast.Node) bool {
	target := withoutWrappers(receiver)
	if target.Kind == ast.KindIdentifier && javaScriptMatch(resourceReceiverName, target.Text()) {
		return true
	}
	if context.Checker == nil {
		return false
	}
	symbol := context.Checker.GetTypeAtLocation(target).Symbol()
	return symbol != nil && resourceTypes[symbol.Name]
}

// releasesResource mirrors releasesResource: `await reader.cancel().catch(() => {})` releases a stream or socket whose
// result was already obtained.
func releasesResource(context *rule.Context, receiver *ast.Node) bool {
	call := withoutWrappers(receiver)
	if call.Kind != ast.KindCallExpression || len(argumentsOf(call)) != 0 {
		return false
	}
	callee := withoutWrappers(call.Expression())
	return callee.Kind == ast.KindPropertyAccessExpression && resourceReleaseMethods[callee.Name().Text()] &&
		isResourceReceiver(context, callee.Expression())
}

// rejectionCallback mirrors rejectionCallback.
func rejectionCallback(call *ast.Node, method string) *ast.Node {
	if method != "catch" && method != "then" {
		return nil
	}
	index := 1
	if method == "catch" {
		index = 0
	}
	callback := elementAt(argumentsOf(call), index)
	if callback == nil || (callback.Kind != ast.KindArrowFunction && callback.Kind != ast.KindFunctionExpression) {
		return nil
	}
	if insideCleanupPath(call) {
		return nil
	}
	// A terminal concise callback hands the logger's return value to the caller as a fallback.
	if callback.Body().Kind != ast.KindBlock && returnsCatchResult(call) {
		return nil
	}
	return callback
}

// handlesRejection mirrors handlesRejection.
func handlesRejection(context *rule.Context, call *ast.Node, receiver *ast.Node) bool {
	return guardsMissingResult(call) || forwardsOriginalPromise(context, call, receiver) ||
		observesPendingField(context, call, receiver) || finalizerCleanup(call, receiver)
}

// swallowedRejection mirrors swallowedRejection; it returns nil where TypeScript returns undefined.
func swallowedRejection(context *rule.Context, node *ast.Node, file string) *rule.Finding {
	access := node.Expression()
	if access.Kind != ast.KindPropertyAccessExpression {
		return nil
	}
	method := access.Name().Text()
	callback := rejectionCallback(node, method)
	if callback == nil {
		return nil
	}
	statement := ast.FindAncestorOrQuit(parentOf(node), func(parent *ast.Node) ast.FindAncestorResult {
		if ast.IsFunctionLike(parent) {
			return ast.FindAncestorQuit
		}
		return ast.ToFindAncestorResult(ast.IsStatement(parent))
	})
	position := node.Pos()
	if statement != nil {
		position = statement.Pos()
	}
	if hasExplanatoryLeadingComment(context, position) {
		return nil
	}
	kind := promiseSwallowKind(context, callback.Body())
	receiver := access.Expression()
	if kind == "" || (kind == "logs" && observesRejection(context, node, receiver, callback)) {
		return nil
	}
	if hasExplanatoryLeadingComment(context, callback.Pos()) || hasExplanatoryLeadingComment(context, receiver.End()) {
		return nil
	}
	if !isRejectionHandler(context, receiver) {
		return nil
	}
	if kind == "empty" && method == "catch" && releasesResource(context, receiver) {
		return nil
	}
	if method == "catch" && callback.Body().Kind == ast.KindBlock && handlesRejection(context, node, receiver) {
		return nil
	}
	line, character := tsx.ECMALineAndCharacter(context.File, context.Start(callback))
	message := "This catch callback only logs the error."
	if kind == "empty" {
		message = "This catch callback is empty."
	}
	contextualReason := rejectionContext(context, node, receiver)
	if contextualReason == "" && kind == "logs" && detachedTaskLogsFailure(node, callback) {
		contextualReason = detachedTaskReason
	}
	finding := rule.NewFinding(file, line+1, character+1, ruleID, message+advice)
	finding.Set("contextualReason", reasonValue(contextualReason))
	return finding
}
