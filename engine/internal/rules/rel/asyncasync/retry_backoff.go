package asyncasync

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/queryloopsrequest"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ruleID in queue_retry_config.go has the same value.
const retryBackoffRuleID = "retry-without-backoff"
const backoffAdvice = "Add exponential backoff with jitter (for example `delay = base * 2 ** attempt + random jitter`)"

var httpPackages = jskit.SetOf("got", "ky", "undici", "axios", "node-fetch", "superagent")

// Whole words of a camelCase or snake_case name, so `maxRetries` and `ATTEMPTS_LEFT` count while
// `entries`, `countries` and `registry` do not.
var retryWords = jskit.SetOf("retry", "retries", "retried", "retrying", "attempt", "attempts", "try", "tries", "trying")

// A word written without boundaries, such as `MAXRETRIES` or `retrycount`, counts when it starts or ends with one of
// these. The short `try` and `tries` are left out because plurals such as `entries` and `countries` end in them.
var retryAffixes = []string{"retry", "retries", "retried", "retrying", "attempt", "attempts", "trying"}
var camelBoundary = jsre.MustCompile(`([a-z\d])([A-Z])`, "g")
var wordSeparator = jsre.MustCompile(`[_$\d]+`, "")

const axiosRetryPackage = "axios-retry"

var axiosRetryExports = jskit.SetOf("default", "axiosRetry")
var delayName = jsre.MustCompile(`sleep|delay|backoff|^wait|settimeout|^pause|throttle`, "i")

type retryTiming struct {
	eligible  bool
	firstWait *ast.Node
}

var immediateRetryBlocks = rule.NewKey[map[*ast.Node]retryTiming]("asyncasync.immediateRetryBlocks")

func isRetryLoopKind(node *ast.Node) bool {
	return node.Kind == ast.KindForStatement || node.Kind == ast.KindWhileStatement || node.Kind == ast.KindDoStatement
}

func rootIdentifier(expression *ast.Node) *ast.Node {
	current := skipOuterExpressions(expression)
	for current.Kind == ast.KindPropertyAccessExpression || current.Kind == ast.KindElementAccessExpression ||
		current.Kind == ast.KindCallExpression {
		current = skipOuterExpressions(expressionOf(current))
	}
	if current.Kind == ast.KindIdentifier {
		return current
	}
	return nil
}

// importedPackage is the module specifier of the import that declares the identifier; false where TypeScript has
// undefined.
func importedPackage(identifier *ast.Node, typeChecker *checker.Checker) (string, bool) {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return "", false
	}
	importDeclaration := tsx.FindAncestor(symbol.Declarations[0], ast.IsImportDeclaration)
	if importDeclaration == nil {
		return "", false
	}
	specifier := importDeclaration.ModuleSpecifier()
	if specifier.Kind != ast.KindStringLiteral {
		return "", false
	}
	return specifier.Text(), true
}

func isNetworkCall(node *ast.Node, context *rule.Context) bool {
	described := queryloopsrequest.DescribeCall(node, nil, nil)
	if described != nil && described.Library == model.HttpLibraryFetch {
		return queryloopsrequest.IsGlobalFetch(described.Receiver, context)
	}
	if described != nil {
		return requestsql.IsDefaultAxios(described.Receiver, context)
	}
	root := rootIdentifier(expressionOf(node))
	if root == nil {
		return false
	}
	packageName, ok := importedPackage(root, context.Checker)
	return ok && httpPackages[packageName]
}

func isRetryWord(word string) bool {
	lowered := jskit.ToLowerCase(word)
	if retryWords[lowered] {
		return true
	}
	for _, affix := range retryAffixes {
		if strings.HasPrefix(lowered, affix) || strings.HasSuffix(lowered, affix) {
			return true
		}
	}
	return false
}

func isRetryName(name string) bool {
	separated := camelBoundary.Replace(name, func(match *jsre.Match) string { return match.Groups[1] + "_" + match.Groups[2] })
	for _, word := range wordSeparator.Split(separated) {
		if isRetryWord(word) {
			return true
		}
	}
	return false
}

func mentionsRetryName(expression *ast.Node) bool {
	found := false
	var visit func(child *ast.Node)
	visit = func(child *ast.Node) {
		if found {
			return
		}
		if child.Kind == ast.KindIdentifier && isRetryName(child.Text()) {
			found = true
		} else {
			tsx.ForEachChild(child, visit)
		}
	}
	visit(expression)
	return found
}

// `for (let attempt = 0; attempt < 3; ...)`, `for (;;)`, `while (true)` and `while (retries-- > 0)`
// retry; `while (queue.length)` does not.
func isRetryLoop(loop *ast.Node) bool {
	if loop.Kind == ast.KindForStatement {
		condition := loop.AsForStatement().Condition
		return condition == nil || mentionsRetryName(condition)
	}
	condition := tsx.Unreparse(loop.Expression())
	return condition.Kind == ast.KindTrueKeyword || mentionsRetryName(condition)
}

// A retry loop leaves through the successful attempt; a loop that never returns or breaks is a
// batch, not a retry.
func containsExit(block *ast.Node, loop *ast.Node) bool {
	found := false
	var visit func(child *ast.Node)
	visit = func(child *ast.Node) {
		if found || ast.IsFunctionLike(child) {
			return
		}
		if child.Kind == ast.KindReturnStatement || child.Kind == ast.KindBreakStatement && collections.BreaksOutOf(child, loop) {
			found = true
		} else {
			tsx.ForEachChild(child, visit)
		}
	}
	visit(block)
	return found
}

func callName(call *ast.Node) string {
	callee := skipOuterExpressions(expressionOf(call))
	if callee.Kind == ast.KindPropertyAccessExpression {
		return callee.Name().Text()
	}
	if callee.Kind == ast.KindIdentifier {
		return callee.Text()
	}
	return ""
}

// A timer in an unused local helper cannot delay retries. Keep inline callbacks
// and referenced helpers, including the executor in await new Promise(...).
func inUnusedHelper(call, loop *ast.Node, typeChecker *checker.Checker) bool {
	for parent := tsx.Parent(call); parent != nil && parent != loop; parent = tsx.Parent(parent) {
		var name *ast.Node
		if ast.IsFunctionDeclaration(parent) {
			name = parent.Name()
		} else if isArrowOrFunctionExpression(parent) && ast.IsVariableDeclaration(tsx.Parent(parent)) {
			name = tsx.Parent(parent).Name()
		}
		if name != nil && ast.IsIdentifier(name) && typeChecker.GetSymbolAtLocation(name) != nil &&
			len(coresyntaxast.ReferencesOf(name, loop, typeChecker)) == 0 {
			return true
		}
	}
	return false
}

// Scheduling a timer in the loop does not pause it. Inside a callback the
// timer might resolve an awaited promise, even when its handle is discarded.
func discardsDelay(call, loop *ast.Node, typeChecker *checker.Checker) bool {
	parent := tsx.Parent(sharedmisc.OutermostExpression(call))
	if parent == nil || (!ast.IsVoidExpression(parent) && !ast.IsExpressionStatement(parent)) {
		return false
	}
	if !coresyntaxast.IsUnshadowedGlobal(skipOuterExpressions(call.Expression()), "setTimeout", typeChecker) {
		return isThenable(typeChecker, typeChecker.GetTypeAtLocation(call))
	}
	for ancestor := parent; ancestor != nil && ancestor != loop; ancestor = tsx.Parent(ancestor) {
		if ast.IsFunctionLike(ancestor) {
			return false
		}
	}
	return true
}

// A for-loop runs its incrementor even after continue. Both sides of a comma
// expression run, but a conditional branch or an uncalled helper may not.
func awaitsRetryIncrement(expression *ast.Node, typeChecker *checker.Checker) bool {
	if expression == nil {
		return false
	}
	step := skipOuterExpressions(expression)
	if ast.IsBinaryExpression(step) && step.AsBinaryExpression().OperatorToken.Kind == ast.KindCommaToken {
		sequence := step.AsBinaryExpression()
		return awaitsRetryIncrement(sequence.Left, typeChecker) || awaitsRetryIncrement(sequence.Right, typeChecker)
	}
	if !ast.IsAwaitExpression(step) {
		return false
	}
	call := skipOuterExpressions(expressionOf(step))
	return ast.IsCallExpression(call) && !ast.IsOptionalChain(call) && delayName.Test(callName(call)) &&
		isThenable(typeChecker, typeChecker.GetTypeAtLocation(call))
}

// An error-specific continue at the start of catch bypasses its following
// delay. Restrict this to a direct retry loop so no outer cleanup or loop
// condition can delay or redirect that continue.
func bypassesCatchDelay(loop, tryBlock, delay *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsWhileStatement(loop) || loop.Expression().Kind != ast.KindTrueKeyword {
		return false
	}
	attempt := tsx.Parent(tryBlock)
	if singleBranchStatement(loop.Statement()) != attempt || attempt.AsTryStatement().FinallyBlock != nil {
		return false
	}
	handler := attempt.AsTryStatement().CatchClause.AsCatchClause()
	steps := tsx.Statements(handler.Block)
	if len(steps) != 2 || steps[1] != delay || !ast.IsIfStatement(steps[0]) {
		return false
	}
	guard := steps[0].AsIfStatement()
	jump := singleBranchStatement(guard.ThenStatement)
	if guard.ElseStatement != nil || !ast.IsContinueStatement(jump) || !continuesLoop(jump, loop) {
		return false
	}
	// A nested catch may already consume the request failure. Only follow a
	// direct fetch, whose network failures reject with a TypeError.
	result := singleBranchStatement(tryBlock)
	if !ast.IsReturnStatement(result) || result.Expression() == nil || !ast.IsAwaitExpression(result.Expression()) {
		return false
	}
	request := skipOuterExpressions(result.Expression().Expression())
	if !ast.IsCallExpression(request) || !coresyntaxast.IsUnshadowedGlobal(request.Expression(), "fetch", typeChecker) {
		return false
	}
	// Evaluating a request argument can pace every attempt, even through a
	// custom thenable with no visible delay call in the loop.
	if awaitsInside(request) {
		return false
	}
	// An unrelated flag or a check of the attempt number may only permit
	// one immediate retry. A network failure can repeat on every attempt.
	condition := skipOuterExpressions(guard.Expression)
	if !ast.IsBinaryExpression(condition) || handler.VariableDeclaration == nil {
		return false
	}
	test := condition.AsBinaryExpression()
	if test.OperatorToken.Kind != ast.KindInstanceOfKeyword || !ast.IsIdentifier(test.Left) ||
		!ast.IsIdentifier(handler.VariableDeclaration.Name()) || test.Left.Text() != handler.VariableDeclaration.Name().Text() {
		return false
	}
	return coresyntaxast.IsUnshadowedGlobal(test.Right, "Error", typeChecker) ||
		coresyntaxast.IsUnshadowedGlobal(test.Right, "TypeError", typeChecker)
}

// A delay statement in the try block runs only if earlier awaits succeeded.
func retryWaits(loop, tryBlock *ast.Node, typeChecker *checker.Checker) retryTiming {
	var firstWait *ast.Node
	var otherWait func(child *ast.Node) bool
	otherWait = func(child *ast.Node) bool {
		if child.Kind == ast.KindCallExpression && delayName.Test(callName(child)) &&
			!inUnusedHelper(child, loop, typeChecker) && !discardsDelay(child, loop, typeChecker) {
			awaited := tsx.Parent(sharedmisc.OutermostExpression(child))
			if !ast.IsAwaitExpression(awaited) {
				return true
			}
			statement := tsx.Parent(sharedmisc.OutermostExpression(awaited))
			if !ast.IsExpressionStatement(statement) {
				return true
			}
			if tsx.Parent(statement) != tryBlock {
				return !bypassesCatchDelay(loop, tryBlock, statement, typeChecker)
			}
			if firstWait == nil {
				firstWait = statement
			}
			return false
		}
		return tsx.ForEachChildUntil(child, otherWait)
	}
	if otherWait(loop.Statement()) || ast.IsForStatement(loop) && awaitsRetryIncrement(loop.AsForStatement().Incrementor, typeChecker) {
		return retryTiming{}
	}
	return retryTiming{eligible: true, firstWait: firstWait}
}

// `continue` with no label targets the nearest loop, so one inside a nested loop restarts that loop instead.
func continuesLoop(block *ast.Node, loop *ast.Node) bool {
	found := false
	var visit func(child *ast.Node, insideNestedLoop bool)
	visit = func(child *ast.Node, insideNestedLoop bool) {
		if found || ast.IsFunctionLike(child) {
			return
		}
		if child.Kind == ast.KindContinueStatement {
			continued := child.Label()
			if continued == nil {
				found = !insideNestedLoop
				return
			}
			// Every consecutive label names this loop, even from a nested loop.
			for parent := tsx.Parent(loop); parent != nil && parent.Kind == ast.KindLabeledStatement; parent = tsx.Parent(parent) {
				if parent.Label().Text() == continued.Text() {
					found = true
					break
				}
			}
			return
		}
		nested := insideNestedLoop || ast.IsIterationStatement(child, false)
		tsx.ForEachChild(child, func(grandchild *ast.Node) { visit(grandchild, nested) })
	}
	visit(block, false)
	return found
}

// A terminal exit in finally overrides even an explicit continue in catch.
// A continue within the same block can still bypass its final exit.
func allowsNextAttempt(block, loop *ast.Node) bool {
	if block == nil {
		return true
	}
	statements := tsx.Statements(block)
	if len(statements) == 0 {
		return true
	}
	last := statements[len(statements)-1]
	if !(last.Kind == ast.KindThrowStatement || last.Kind == ast.KindReturnStatement ||
		last.Kind == ast.KindBreakStatement && collections.BreaksOutOf(last, loop) ||
		collections.BranchEndsLoop(last, loop)) {
		return true
	}
	return continuesLoop(block, loop)
}

func retryPathOpen(attempt, loop *ast.Node) bool {
	if !allowsNextAttempt(attempt.AsTryStatement().CatchClause.AsCatchClause().Block, loop) {
		return false
	}
	// A surrounding try/finally also runs before control reaches the loop.
	for child, parent := attempt.AsTryStatement().CatchClause, attempt; parent != loop; child, parent = parent, tsx.Parent(parent) {
		if parent.Kind == ast.KindTryStatement {
			cleanup := parent.AsTryStatement().FinallyBlock
			if cleanup != child && !allowsNextAttempt(cleanup, loop) {
				return false
			}
		}
	}
	return true
}

func retriesImmediately(node *ast.Node, context *rule.Context) bool {
	child := node
	var tryStatement *ast.Node
	for parent := tsx.Parent(node); parent != nil && !ast.IsFunctionLike(parent); child, parent = parent, tsx.Parent(parent) {
		if tryStatement == nil && parent.Kind == ast.KindTryStatement && parent.AsTryStatement().TryBlock == child &&
			parent.AsTryStatement().CatchClause != nil {
			tryStatement = parent
		}
		if tryStatement == nil || !isRetryLoopKind(parent) {
			continue
		}
		// Calls share the delay analysis but can fall on opposite sides of a wait.
		blocks := immediateRetryBlocks.InFile(context, func() map[*ast.Node]retryTiming { return map[*ast.Node]retryTiming{} })
		timing, known := blocks[tryStatement]
		if !known {
			tryBlock := tryStatement.AsTryStatement().TryBlock
			if isRetryLoop(parent) && containsExit(tryBlock, parent) && retryPathOpen(tryStatement, parent) {
				timing = retryWaits(parent, tryBlock, context.Checker)
			}
			blocks[tryStatement] = timing
		}
		if !timing.eligible || timing.firstWait == nil {
			return timing.eligible
		}
		return node.End() <= timing.firstWait.Pos() && ast.IsAwaitExpression(tsx.Parent(sharedmisc.OutermostExpression(node)))
	}
	return false
}

func checkRetryLoop(node *ast.Node, context *rule.Context) {
	if !retriesImmediately(node, context) {
		return
	}
	if !isNetworkCall(node, context) {
		return
	}
	context.Report(
		node,
		retryBackoffRuleID,
		"This request is retried in a loop with no wait between attempts, so a struggling server is hit again at full speed. "+backoffAdvice+" before the next attempt.",
		"",
		nil,
	)
}

func lacksRetryDelay(options *ast.Node) bool {
	if options == nil {
		return true
	}
	literal := optionsLiteral(options)
	if literal == nil || optionValue(literal, "retryDelay") != nil {
		return false
	}
	if retries := optionValue(literal, "retries"); retries != nil {
		value := skipOuterExpressions(retries)
		if ast.IsNumericLiteral(value) {
			count, valid := jskit.ToNumber(value.Text())
			return !valid || count != 0
		}
	}
	return true
}

// The configuring function itself, not a named helper such as `exponentialDelay`, which takes no options.
func isAxiosRetryFunction(callee *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(callee)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	declaration := symbol.Declarations[0]
	if declaration.Kind == ast.KindImportClause {
		return true
	}
	if declaration.Kind != ast.KindImportSpecifier {
		return false
	}
	imported := declaration.PropertyName()
	if imported == nil {
		imported = declaration.Name()
	}
	return axiosRetryExports[imported.Text()]
}

func checkAxiosRetry(node *ast.Node, context *rule.Context) {
	callee := skipOuterExpressions(expressionOf(node))
	if callee.Kind != ast.KindIdentifier || !lacksRetryDelay(argumentAt(node, 1)) {
		return
	}
	if packageName, ok := importedPackage(callee, context.Checker); !ok || packageName != axiosRetryPackage {
		return
	}
	if !isAxiosRetryFunction(callee, context.Checker) {
		return
	}
	context.Report(
		node,
		retryBackoffRuleID,
		"axios-retry waits 0 ms between attempts unless `retryDelay` is set. "+backoffAdvice+": pass `retryDelay: axiosRetry.exponentialDelay`.",
		"Another interceptor or a custom adapter may already delay retries, which this check cannot see.",
		nil,
	)
}

func RetryBackoffCheck(node *ast.Node, context *rule.Context) {
	checkAxiosRetry(node, context)
	checkQueueRetryConfig(node, context)
	checkRetryLoop(node, context)
	checkSuperagentRetry(node, context)
}
