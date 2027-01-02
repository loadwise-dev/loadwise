package coresuspicious

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource2"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	settlementReason         = "The caller checks whether its promise settled before a timeout. Verify that rejection should count as settlement."
	documentedCatchReason    = "The enclosing catch documents a fallback. Verify that it also applies to this explicitly discarded task."
	cancelledAnimationReason = "A cancelled animation can reject its completion promise. Check whether the completion handler can also fail."
	cleanupPromiseReason     = "This observes a cleanup promise. Verify whether a failure should be logged or propagated."
	detachedTaskReason       = "This detached task logs its own failure. Verify that the caller does not depend on its result."
)

func isPromiseTypeNode(typeNode *ast.Node) bool {
	if typeNode == nil || typeNode.Kind != ast.KindTypeReference {
		return false
	}
	typeName := typeNode.AsTypeReferenceNode().TypeName
	return typeName.Kind == ast.KindIdentifier && (typeName.Text() == "Promise" || typeName.Text() == "PromiseLike")
}

func declaresPromiseParameter(node *ast.Node, name string) bool {
	if !ast.IsFunctionLike(node) {
		return false
	}
	for _, parameter := range tsx.Parameters(node) {
		if isIdentifierNamed(parameter.Name(), name) && isPromiseTypeNode(tsx.DeclaredType(parameter)) {
			return true
		}
	}
	return false
}

func isPromiseTypedName(name string, scopeNode *ast.Node) bool {
	for current := scopeNode; current != nil; current = tsx.Parent(current) {
		if ast.IsFunctionLike(current) {
			if parameter := parameterNamed(current, name); parameter != nil {
				return isPromiseTypeNode(tsx.DeclaredType(parameter))
			}
		}
		if !isBlockOrSourceFile(current) {
			continue
		}
		if declaration := variableNamed(current, name); declaration != nil {
			initializer := tsx.Unreparse(declaration.Initializer())
			return isPromiseTypeNode(tsx.DeclaredType(declaration)) || (initializer != nil && isPromiseReceiver(initializer, false))
		}
	}
	return false
}

func parameterNamed(function *ast.Node, name string) *ast.Node {
	for _, parameter := range tsx.Parameters(function) {
		if isIdentifierNamed(parameter.Name(), name) {
			return parameter
		}
	}
	return nil
}

// variableNamed is the first variable that the block's own statements declare under name.
func variableNamed(block *ast.Node, name string) *ast.Node {
	for _, statement := range tsx.Statements(block) {
		if statement.Kind != ast.KindVariableStatement {
			continue
		}
		for _, declaration := range declarationsOf(statement) {
			if isIdentifierNamed(declaration.Name(), name) {
				return declaration
			}
		}
	}
	return nil
}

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

// isPromiseReceiver is isPromiseReceiver; lookup is its allowLookup argument.
func isPromiseReceiver(expression *ast.Node, lookup bool) bool {
	receiver := coreresource2.WithoutWrappers(expression)
	if receiver.Kind == ast.KindNewExpression && isIdentifierNamed(expressionOf(receiver), "Promise") {
		return true
	}
	if receiver.Kind == ast.KindCallExpression {
		callee := coreresource2.WithoutWrappers(expressionOf(receiver))
		if callee.Kind == ast.KindPropertyAccessExpression {
			if isIdentifierNamed(coreresource2.WithoutWrappers(expressionOf(callee)), "Promise") {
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

// promiseSwallowKind is "empty", "logs" or "" where TypeScript returns undefined.
func promiseSwallowKind(context *rule.Context, body *ast.Node) swallowKindName {
	if body.Kind != ast.KindBlock {
		if hasLeadingComments(context, body.Pos()) || hasTrailingComments(context, body.Pos()) || hasTrailingComments(context, body.End()) {
			return ""
		}
		expression := coreresource2.WithoutWrappers(body)
		call := expression
		if expression.Kind == ast.KindAwaitExpression {
			call = coreresource2.WithoutWrappers(expressionOf(expression))
		}
		if call.Kind == ast.KindCallExpression && coreresource2.IsLoggingCall(call) && !coreresource2.FallbackWording.Test(coreresource2.MessageText(call)) {
			return swallowLogs
		}
		return ""
	}
	if coreresource2.HasComment(context.File, body) {
		return ""
	}
	statements := tsx.Statements(body)
	if len(statements) == 0 {
		return swallowEmpty
	}
	if everyStatement(statements, coreresource2.IsLoggingCall) && !coreresource2.LogExplainsFallback(statements) {
		return swallowLogs
	}
	return ""
}

func returnsCatchResult(call *ast.Node) bool {
	parent := tsx.Parent(sharedmisc.OutermostExpression(call))
	owner := parent
	if parent.Kind == ast.KindAwaitExpression {
		owner = tsx.Parent(sharedmisc.OutermostExpression(parent))
	}
	return owner.Kind == ast.KindReturnStatement || owner.Kind == ast.KindArrowFunction
}

// An empty or log-only block resolves to undefined. The next guard handles precisely that result.
func guardsMissingResult(call *ast.Node) bool {
	awaited := tsx.Parent(sharedmisc.OutermostExpression(call))
	if awaited.Kind != ast.KindAwaitExpression {
		return false
	}
	declaration := tsx.Parent(sharedmisc.OutermostExpression(awaited))
	if declaration.Kind != ast.KindVariableDeclaration || declaration.Name().Kind != ast.KindIdentifier {
		return false
	}
	list := tsx.Parent(declaration)
	if list.Kind != ast.KindVariableDeclarationList || len(list.AsVariableDeclarationList().Declarations.Nodes) != 1 ||
		tsx.Parent(list).Kind != ast.KindVariableStatement {
		return false
	}
	guard := coreresource2.NextStatement(tsx.Parent(list))
	if !isKind(guard, ast.KindIfStatement) {
		return false
	}
	condition := coreresource2.WithoutWrappers(tsx.Unreparse(guard.AsIfStatement().Expression))
	if condition.Kind != ast.KindPrefixUnaryExpression || condition.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken {
		return false
	}
	target := coreresource2.WithoutWrappers(tsx.Unreparse(condition.AsPrefixUnaryExpression().Operand))
	return target.Kind == ast.KindIdentifier && target.Text() == declaration.Name().Text() &&
		coreresource2.ReportsFailure(guard.AsIfStatement().ThenStatement)
}

// Attaching a no-op rejection observer does not change the original promise.
// Require that the next statement still hands that very promise to the caller.
func forwardsOriginalPromise(context *rule.Context, call *ast.Node, receiver *ast.Node) bool {
	if context.Checker == nil || receiver.Kind != ast.KindIdentifier {
		return false
	}
	statement := tsx.Parent(sharedmisc.OutermostExpression(call))
	if statement.Kind != ast.KindExpressionStatement {
		return false
	}
	next := coreresource2.NextStatement(statement)
	if next == nil {
		return false
	}
	returned := next
	if next.Kind == ast.KindTryStatement && next.AsTryStatement().CatchClause == nil {
		returned = elementAt(tsx.Statements(next.AsTryStatement().TryBlock), 0)
	}
	if returned == nil || returned.Kind != ast.KindReturnStatement || tsx.Unreparse(returned.Expression()) == nil {
		return false
	}
	binding := context.Checker.GetSymbolAtLocation(receiver)
	if binding == nil {
		return false
	}
	samePromise := func(node *ast.Node) bool {
		return node.Kind == ast.KindIdentifier && context.Checker.GetSymbolAtLocation(node) == binding
	}
	returnedExpression := tsx.Unreparse(returned.Expression())
	value := returnedExpression
	if returnedExpression.Kind == ast.KindAwaitExpression {
		value = expressionOf(returnedExpression)
	}
	if samePromise(value) {
		return true
	}
	if value.Kind != ast.KindCallExpression || expressionOf(value).Kind != ast.KindPropertyAccessExpression ||
		expressionOf(value).Name().Text() != "race" || !coresyntaxast.IsUnshadowedGlobal(expressionOf(expressionOf(value)), "Promise", context.Checker) {
		return false
	}
	candidates := tsx.Unreparse(elementAt(tsx.Arguments(value), 0))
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

func rejectedAnimation(context *rule.Context, receiver *ast.Node) bool {
	if receiver.Kind != ast.KindCallExpression || expressionOf(receiver).Kind != ast.KindPropertyAccessExpression ||
		expressionOf(receiver).Name().Text() != "then" {
		return false
	}
	completed := expressionOf(expressionOf(receiver))
	if completed.Kind != ast.KindPropertyAccessExpression || completed.Name().Text() != "finished" {
		return false
	}
	animation := expressionOf(completed)
	if symbol := context.Checker.GetTypeAtLocation(animation).Symbol(); symbol != nil && symbol.Name == "Animation" {
		return true
	}
	var initial *ast.Node
	if binding := context.Checker.GetSymbolAtLocation(animation); binding != nil && binding.ValueDeclaration != nil &&
		binding.ValueDeclaration.Kind == ast.KindVariableDeclaration {
		initial = tsx.Unreparse(binding.ValueDeclaration.Initializer())
	}
	return initial != nil && initial.Kind == ast.KindCallExpression &&
		expressionOf(initial).Kind == ast.KindPropertyAccessExpression && expressionOf(initial).Name().Text() == "animate"
}

var (
	timeoutName            = jsre.MustCompile(`timeout`, "i")
	settlementFunctionName = jsre.MustCompile(`settl`, "i")
)

func checksSettlement(context *rule.Context, call *ast.Node, receiver *ast.Node) bool {
	if receiver.Kind != ast.KindIdentifier {
		return false
	}
	limit := tsx.Parent(call)
	if limit.Kind != ast.KindCallExpression || elementAt(tsx.Arguments(limit), 0) != call ||
		tsx.Parent(limit).Kind != ast.KindAwaitExpression || !timeoutName.Test(lastName(coreresource2.CalleeNames(limit))) {
		return false
	}
	statement := tsx.Parent(tsx.Parent(limit))
	block := tsx.Parent(statement)
	if statement.Kind != ast.KindExpressionStatement || !isKind(block, ast.KindBlock) ||
		!isKind(tsx.Parent(block), ast.KindTryStatement) || tsx.Parent(block).AsTryStatement().TryBlock != block {
		return false
	}
	statements := tsx.Statements(block)
	if len(statements) != 2 || statements[0] != statement {
		return false
	}
	success := statements[1]
	var failure []*ast.Node
	if catchClause := tsx.Parent(block).AsTryStatement().CatchClause; catchClause != nil {
		failure = tsx.Statements(catchClause.AsCatchClause().Block)
	}
	owner := coresyntaxast.EnclosingFunction(call)
	return owner != nil && declaresPromiseParameter(owner, receiver.Text()) && owner.Name() != nil &&
		settlementFunctionName.Test(context.NodeText(owner.Name())) &&
		success.Kind == ast.KindReturnStatement && returnsKeyword(success, ast.KindTrueKeyword) &&
		len(failure) == 1 && failure[0].Kind == ast.KindReturnStatement && returnsKeyword(failure[0], ast.KindFalseKeyword)
}

// returnsKeyword is `statement.expression?.kind === kind` for a return statement.
func returnsKeyword(statement *ast.Node, kind ast.Kind) bool {
	expression := tsx.Unreparse(statement.Expression())
	return expression != nil && expression.Kind == kind
}

// rejectionContext is the contextualReason of a finding, "" where TypeScript returns undefined.
func rejectionContext(context *rule.Context, call *ast.Node, receiver *ast.Node) string {
	if context.Checker == nil {
		return ""
	}
	if checksSettlement(context, call, receiver) {
		return settlementReason
	}
	discard := tsx.Parent(sharedmisc.OutermostExpression(call))
	if discard.Kind == ast.KindVoidExpression {
		block := tsx.Parent(tsx.Parent(discard))
		if isKind(block, ast.KindBlock) && isKind(tsx.Parent(block), ast.KindTryStatement) {
			tryStatement := tsx.Parent(block).AsTryStatement()
			if tryStatement.TryBlock == block && tryStatement.CatchClause != nil &&
				len(tsx.Statements(tryStatement.CatchClause.AsCatchClause().Block)) == 0 &&
				coreresource2.HasComment(ast.GetSourceFileOfNode(call), tryStatement.CatchClause.AsCatchClause().Block) {
				return documentedCatchReason
			}
		}
		if rejectedAnimation(context, receiver) {
			return cancelledAnimationReason
		}
	}
	if discard.Kind != ast.KindExpressionStatement || receiver.Kind != ast.KindCallExpression ||
		expressionOf(receiver).Kind != ast.KindPropertyAccessExpression || expressionOf(receiver).Name().Text() != "resolve" ||
		!coresyntaxast.IsUnshadowedGlobal(expressionOf(expressionOf(receiver)), "Promise", context.Checker) {
		return ""
	}
	cleanup := tsx.Unreparse(elementAt(tsx.Arguments(receiver), 0))
	if cleanup != nil && cleanup.Kind == ast.KindCallExpression && len(tsx.Arguments(cleanup)) == 0 &&
		coreresource2.CleanupMethods[lastName(coreresource2.CalleeNames(cleanup))] {
		return cleanupPromiseReason
	}
	return ""
}

var pendingFieldComment = jsre.MustCompile(`\bsuppress unhandled rejection\b`, "i")

func observesPendingField(context *rule.Context, call *ast.Node, receiver *ast.Node) bool {
	if context.Checker == nil || !isKind(tsx.Parent(sharedmisc.OutermostExpression(call)), ast.KindExpressionStatement) {
		return false
	}
	if receiver.Kind != ast.KindPropertyAccessExpression || expressionOf(receiver).Kind != ast.KindThisKeyword ||
		receiver.Name().Kind != ast.KindIdentifier {
		return false
	}
	owner := tsx.FindAncestor(call, ast.IsClassLike)
	if owner == nil {
		return false
	}
	// call.getFullText().slice(0, call.getLeadingTriviaWidth())
	leadingTrivia := context.Text[call.Pos():context.Start(call)]
	if !pendingFieldComment.Test(leadingTrivia) {
		return false
	}
	for _, reference := range coresyntaxast.ReferencesOf(receiver.Name(), owner, context.Checker) {
		parent := tsx.Parent(reference)
		if parent.Kind == ast.KindPropertyAccessExpression && expressionOf(parent).Kind == ast.KindThisKeyword &&
			isKind(tsx.Parent(sharedmisc.OutermostExpression(parent)), ast.KindAwaitExpression) {
			return true
		}
	}
	return false
}

var finalizerName = jsre.MustCompile(`^(?:cleanup|dispose|unlink|rm|close)$`, "")

func finalizerCleanup(call *ast.Node, receiver *ast.Node) bool {
	if receiver.Kind != ast.KindCallExpression || !finalizerName.Test(lastName(coreresource2.CalleeNames(receiver))) {
		return false
	}
	callback := tsx.Parent(sharedmisc.OutermostExpression(call))
	if callback.Kind != ast.KindArrowFunction {
		return false
	}
	finalizer := tsx.Parent(callback)
	return finalizer.Kind == ast.KindCallExpression && elementAt(tsx.Arguments(finalizer), 0) == callback &&
		expressionOf(finalizer).Kind == ast.KindPropertyAccessExpression && expressionOf(finalizer).Name().Text() == "finally"
}

// A terminal background task has no success continuation. Require an explicit discard or a
// timer callback and a logger that actually receives the rejection.
func observesRejection(context *rule.Context, call *ast.Node, receiver *ast.Node, callback *ast.Node) bool {
	if !logsRejection(callback) {
		return false
	}
	parent := tsx.Parent(sharedmisc.OutermostExpression(call))
	statement := parent
	if parent.Kind == ast.KindVoidExpression {
		statement = tsx.Parent(sharedmisc.OutermostExpression(parent))
	}
	if statement.Kind != ast.KindExpressionStatement {
		return false
	}
	body := tsx.Parent(statement)
	if !isKind(body, ast.KindBlock) || last(tsx.Statements(body)) != statement {
		return false
	}
	owner := tsx.Parent(body)
	if !ast.IsFunctionLike(owner) {
		return false
	}
	if parent.Kind == ast.KindVoidExpression {
		return true
	}
	// Observing a caller-supplied promise leaves the original rejection visible to the caller.
	ownerType := tsx.DeclaredType(owner)
	if len(tsx.Statements(body)) == 1 && receiver.Kind == ast.KindIdentifier && ownerType != nil && ownerType.Kind == ast.KindVoidKeyword {
		return declaresPromiseParameter(owner, receiver.Text())
	}
	timer := tsx.Parent(owner)
	return context.Checker != nil && isKind(timer, ast.KindCallExpression) && elementAt(tsx.Arguments(timer), 0) == owner &&
		coresyntaxast.IsUnshadowedGlobal(expressionOf(timer), "setTimeout", context.Checker)
}

// A single logging statement observes the same rejection as a concise arrow. A generator body never runs.
func rejectionLogger(callback *ast.Node) (errorName *ast.Node, logger *ast.Node) {
	parameters := tsx.Parameters(callback)
	if len(parameters) == 0 || (ast.IsFunctionExpression(callback) && callback.AsFunctionExpression().AsteriskToken != nil) {
		return nil, nil
	}
	errorName = parameters[0].Name()
	if errorName.Kind != ast.KindIdentifier {
		return nil, nil
	}
	if ast.IsBlock(callback.Body()) {
		statements := tsx.Statements(callback.Body())
		if len(statements) != 1 {
			return nil, nil
		}
		return errorName, coreresource2.CallOf(statements[0])
	}
	logger = coreresource2.WithoutWrappers(callback.Body())
	if logger.Kind != ast.KindCallExpression {
		return nil, nil
	}
	return errorName, logger
}

func logsRejection(callback *ast.Node) bool {
	errorName, logger := rejectionLogger(callback)
	if logger == nil {
		return false
	}
	for _, argument := range tsx.Arguments(logger) {
		value := argument
		if argument.Kind == ast.KindPropertyAccessExpression && argument.Name().Text() == "stack" {
			value = expressionOf(argument)
		}
		if value.Kind == ast.KindIdentifier && value.Text() == errorName.Text() {
			return true
		}
	}
	return false
}

// A message or context object is weaker evidence than passing the rejection itself.
func logsRejectionInContext(callback *ast.Node) bool {
	errorName, logger := rejectionLogger(callback)
	if logger == nil {
		return false
	}
	for _, argument := range tsx.Arguments(logger) {
		if ast.IsPropertyAccessExpression(argument) && argument.Name().Text() == "message" && isIdentifierNamed(expressionOf(argument), errorName.Text()) {
			return true
		}
		if argument.Kind != ast.KindObjectLiteralExpression {
			continue
		}
		for _, property := range argument.AsObjectLiteralExpression().Properties.Nodes {
			if property.Kind == ast.KindShorthandPropertyAssignment && property.Name().Text() == errorName.Text() {
				return true
			}
			if property.Kind == ast.KindPropertyAssignment && isKind(tsx.Unreparse(property.Initializer()), ast.KindIdentifier) &&
				tsx.Unreparse(property.Initializer()).Text() == errorName.Text() {
				return true
			}
		}
	}
	return false
}

// A detached task (not awaited, not returned) that logs its own rejection is the usual shape of
// secondary bookkeeping, but only the author knows whether the caller needs its result.
func detachedTaskLogsFailure(call *ast.Node, callback *ast.Node) bool {
	if !logsRejection(callback) && !logsRejectionInContext(callback) {
		return false
	}
	statement := tsx.Parent(sharedmisc.OutermostExpression(call))
	return statement.Kind == ast.KindExpressionStatement && coresyntaxast.EnclosingFunction(statement) != nil
}

var resourceReleaseMethods = map[string]bool{"cancel": true, "close": true, "destroy": true, "release": true, "disconnect": true}

// Streams, sockets and handles whose release only frees the resource. `subscription.cancel()` or
// `order.close()` can be a business operation whose failure matters, so other receivers stay reported.
var resourceTypes = map[string]bool{
	"ReadableStream": true, "ReadableStreamDefaultReader": true, "ReadableStreamBYOBReader": true, "WritableStream": true,
	"WritableStreamDefaultWriter": true, "Readable": true, "Writable": true, "Duplex": true, "Transform": true,
	"Socket": true, "WebSocket": true, "FileHandle": true, "PoolClient": true,
}

var resourceReceiverName = jsre.MustCompile(`(?:reader|writer|stream|socket|filehandle)$`, "i")

func isResourceReceiver(context *rule.Context, receiver *ast.Node) bool {
	target := coreresource2.WithoutWrappers(receiver)
	if target.Kind == ast.KindIdentifier && resourceReceiverName.Test(target.Text()) {
		return true
	}
	if context.Checker == nil {
		return false
	}
	symbol := context.Checker.GetTypeAtLocation(target).Symbol()
	return symbol != nil && resourceTypes[symbol.Name]
}

// `await reader.cancel().catch(() => {})` releases a stream or socket whose result was already obtained.
func releasesResource(context *rule.Context, receiver *ast.Node) bool {
	call := coreresource2.WithoutWrappers(receiver)
	if call.Kind != ast.KindCallExpression || len(tsx.Arguments(call)) != 0 {
		return false
	}
	callee := coreresource2.WithoutWrappers(expressionOf(call))
	return callee.Kind == ast.KindPropertyAccessExpression && resourceReleaseMethods[callee.Name().Text()] &&
		isResourceReceiver(context, expressionOf(callee))
}

func inlineRejectionCallback(call *ast.Node, method string) *ast.Node {
	if method != "catch" && method != "then" {
		return nil
	}
	index := 1
	if method == "catch" {
		index = 0
	}
	callback := tsx.Unreparse(elementAt(tsx.Arguments(call), index))
	if callback == nil || (callback.Kind != ast.KindArrowFunction && callback.Kind != ast.KindFunctionExpression) {
		return nil
	}
	return callback
}

func handlesRejection(context *rule.Context, call *ast.Node, receiver *ast.Node) bool {
	return guardsMissingResult(call) || forwardsOriginalPromise(context, call, receiver) ||
		observesPendingField(context, call, receiver) || finalizerCleanup(call, receiver)
}

type rejectionCall struct {
	node     *ast.Node
	access   *ast.Node
	callback *ast.Node
	method   string
}

// swallowedRejection returns nil where TypeScript returns undefined.
func swallowedRejection(context *rule.Context, call rejectionCall, file string) *rule.Finding {
	node, access, callback, method := call.node, call.access, call.callback, call.method
	if coreresource2.InsideCleanupPath(node) {
		return nil
	}
	// A terminal concise callback hands the logger's return value to the caller as a fallback.
	if callback.Body().Kind != ast.KindBlock && returnsCatchResult(node) {
		return nil
	}
	statement := ast.FindAncestorOrQuit(tsx.Parent(node), func(parent *ast.Node) ast.FindAncestorResult {
		if ast.IsFunctionLike(parent) {
			return ast.FindAncestorQuit
		}
		return ast.ToFindAncestorResult(ast.IsStatement(parent))
	})
	position := node.Pos()
	if statement != nil {
		position = statement.Pos()
	}
	if coreresource2.HasExplanatoryLeadingComment(context.File, position) {
		return nil
	}
	kind := promiseSwallowKind(context, callback.Body())
	receiver := expressionOf(access)
	if kind == "" || (kind == swallowLogs && observesRejection(context, node, receiver, callback)) {
		return nil
	}
	if coreresource2.HasExplanatoryLeadingComment(context.File, callback.Pos()) || coreresource2.HasExplanatoryLeadingComment(context.File, receiver.End()) {
		return nil
	}
	if !isRejectionHandler(context, receiver) {
		return nil
	}
	if kind == swallowEmpty && method == "catch" && releasesResource(context, receiver) {
		return nil
	}
	if method == "catch" && callback.Body().Kind == ast.KindBlock && handlesRejection(context, node, receiver) {
		return nil
	}
	line, character := tsx.ECMALineAndCharacter(context.File, context.Start(callback))
	message := "This catch callback only logs the error."
	if kind == swallowEmpty {
		message = "This catch callback is empty."
	}
	contextualReason := rejectionContext(context, node, receiver)
	if contextualReason == "" && kind == swallowLogs && detachedTaskLogsFailure(node, callback) {
		contextualReason = detachedTaskReason
	}
	finding := rule.NewFinding(file, line+1, character+1, "swallowed-error", message+coreresource2.Advice)
	finding.Set("contextualReason", reasonValue(contextualReason))
	if contextualReason == "" && kind == swallowLogs && method == "catch" && logsCommandFailure(context, node, callback) {
		finding.Set("confidence", "confirmed").Set("confidenceReason", evidence.UnsettledExecutor)
	}
	return finding
}
