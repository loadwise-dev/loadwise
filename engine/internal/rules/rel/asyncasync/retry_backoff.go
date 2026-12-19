// Port of lib/performance/async/retry-backoff.ts.
package asyncasync

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/rel/queryloopsrequest"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsql"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// retryBackoffRuleID is RULE_ID of retry-backoff.ts (queue-retry-config.ts declares ruleID, the same value).
const retryBackoffRuleID = "retry-without-backoff"
const backoffAdvice = "Add exponential backoff with jitter (for example `delay = base * 2 ** attempt + random jitter`)"

var httpPackages = stringSet("got", "ky", "undici", "axios", "node-fetch", "superagent")

// Whole words of a camelCase or snake_case name, so `maxRetries` and `ATTEMPTS_LEFT` count while
// `entries`, `countries` and `registry` do not.
var retryWords = stringSet("retry", "retries", "retried", "retrying", "attempt", "attempts", "try", "tries", "trying")

// A word written without boundaries, such as `MAXRETRIES` or `retrycount`, counts when it starts or ends with one of
// these. The short `try` and `tries` are left out because plurals such as `entries` and `countries` end in them.
var retryAffixes = []string{"retry", "retries", "retried", "retrying", "attempt", "attempts", "trying"}
var camelBoundary = jsre.MustCompile(`([a-z\d])([A-Z])`, "g")
var wordSeparator = jsre.MustCompile(`[_$\d]+`, "")

const axiosRetryPackage = "axios-retry"

var axiosRetryExports = stringSet("default", "axiosRetry")
var delayName = jsre.MustCompile(`sleep|delay|backoff|^wait|settimeout|^pause|throttle`, "i")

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
func containsExit(block *ast.Node) bool {
	found := false
	var visit func(child *ast.Node)
	visit = func(child *ast.Node) {
		if ast.IsFunctionLike(child) {
			return
		}
		if child.Kind == ast.KindReturnStatement || child.Kind == ast.KindBreakStatement {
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

func waitsInside(loop *ast.Node) bool {
	found := false
	var visit func(child *ast.Node)
	visit = func(child *ast.Node) {
		if found {
			return
		}
		if child.Kind == ast.KindCallExpression && delayName.Test(callName(child)) {
			found = true
		} else {
			tsx.ForEachChild(child, visit)
		}
	}
	visit(loop.Statement())
	return found
}

// `continue` with no label targets the nearest loop, so one inside a nested loop restarts that loop instead.
func continuesLoop(block *ast.Node, loop *ast.Node) bool {
	label := ""
	hasLabel := false
	if parent := tsx.Parent(loop); parent != nil && parent.Kind == ast.KindLabeledStatement {
		label = parent.Label().Text()
		hasLabel = true
	}
	found := false
	var visit func(child *ast.Node, insideNestedLoop bool)
	visit = func(child *ast.Node, insideNestedLoop bool) {
		if found || ast.IsFunctionLike(child) {
			return
		}
		if child.Kind == ast.KindContinueStatement {
			if continued := child.Label(); continued != nil {
				found = hasLabel && continued.Text() == label
			} else {
				found = !insideNestedLoop
			}
			return
		}
		nested := insideNestedLoop || ast.IsIterationStatement(child, false)
		tsx.ForEachChild(child, func(grandchild *ast.Node) { visit(grandchild, nested) })
	}
	visit(block, false)
	return found
}

// A catch that ends in `throw`, `return` or `break` gives up instead of starting another attempt, unless it can
// `continue` the loop first, as in `if (attempt < max) continue; throw error;`.
func catchStartsNextAttempt(tryStatement *ast.Node, loop *ast.Node) bool {
	catchClause := tryStatement.AsTryStatement().CatchClause
	if catchClause == nil {
		return true
	}
	catchBlock := catchClause.AsCatchClause().Block
	statements := tsx.Statements(catchBlock)
	if len(statements) == 0 {
		return true
	}
	last := statements[len(statements)-1]
	if !(last.Kind == ast.KindThrowStatement || last.Kind == ast.KindReturnStatement || last.Kind == ast.KindBreakStatement) {
		return true
	}
	return continuesLoop(catchBlock, loop)
}

// The loop that retries `node` after the catch of the try that holds it, within the same function.
func retryLoopOf(node *ast.Node) *ast.Node {
	child := node
	var tryStatement *ast.Node
	for parent := tsx.Parent(node); parent != nil && !ast.IsFunctionLike(parent); child, parent = parent, tsx.Parent(parent) {
		if tryStatement == nil && parent.Kind == ast.KindTryStatement && parent.AsTryStatement().TryBlock == child &&
			parent.AsTryStatement().CatchClause != nil {
			tryStatement = parent
		}
		if tryStatement != nil && isRetryLoopKind(parent) {
			if containsExit(tryStatement.AsTryStatement().TryBlock) && catchStartsNextAttempt(tryStatement, parent) && isRetryLoop(parent) {
				return parent
			}
			return nil
		}
	}
	return nil
}

func checkRetryLoop(node *ast.Node, context *rule.Context) {
	loop := retryLoopOf(node)
	if loop == nil || waitsInside(loop) {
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
	literal := skipOuterExpressions(options)
	if literal.Kind != ast.KindObjectLiteralExpression {
		return false
	}
	for _, property := range literal.Properties() {
		if property.Kind == ast.KindSpreadAssignment {
			return false
		}
	}
	for _, property := range literal.Properties() {
		if name, known := coresyntaxast.StaticPropertyName(property.Name(), nil); known && name == "retryDelay" {
			return false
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

// RetryBackoffCheck is check of retry-backoff.ts.
func RetryBackoffCheck(node *ast.Node, context *rule.Context) {
	checkAxiosRetry(node, context)
	checkQueueRetryConfig(node, context)
	checkRetryLoop(node, context)
	checkSuperagentRetry(node, context)
}
