package swallowed

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
)

// Port of lib/reliability/swallowed-error-helpers.ts.

var (
	loggerNames    = map[string]bool{"console": true, "logger": true, "log": true}
	loggingMethods = map[string]bool{"log": true, "info": true, "warn": true, "error": true, "debug": true, "trace": true, "fatal": true, "dir": true, "table": true}
	cleanupMethods = map[string]bool{"close": true, "destroy": true, "release": true, "rollback": true, "disconnect": true, "end": true, "unlink": true, "rm": true, "kill": true}

	thisLoggerName   = regexp.MustCompile(`(?i)^_?(?:logger|log)$`)
	fallbackWording  = regexp.MustCompile(`(?i)\b(?:continu|without\b|will recover|fall(?:ing|s)? ?back|skipp|best[- ]effort|ignor|non[- ]blocking|will retry|waiting for|deferred\b[^.\n]*\bto (?:the )?\w+ job\b)`)
	explanatoryWords = regexp.MustCompile(`(?i)\b(?:error|errors|exception|exceptions|fails?|failed|failing|failure|failures|throw|throws|thrown|reject|rejects|rejected|safe|ignore|ignored|ignoring|fall back|fallback|optional|best[- ]effort|non[- ]blocking|without blocking|never block|retry|retries|swallow|swallowed|expected|benign|harmless|no[- ]?op|will recover|defaults?|missing|continu\w*|skipp\w*|lint|eslint|loadwise)\b`)
	failureStatus    = regexp.MustCompile(`^[45]\d\d$`)
)

// advice is `advice`: the sentence every swallowed-error message ends with.
const advice = " The failure is hidden from the caller, so the code carries on as if it had succeeded. Rethrow, return an error value, record a failure status, or add a comment saying why ignoring the error is safe."

// callOf mirrors callOf: the call an expression statement makes, with or without `await`.
func callOf(statement *ast.Node) *ast.Node {
	if !isKind(statement, ast.KindExpressionStatement) {
		return nil
	}
	expression := unreparse(statement.Expression())
	if expression.Kind == ast.KindAwaitExpression {
		expression = unreparse(expression.Expression())
	}
	if expression.Kind == ast.KindCallExpression {
		return expression
	}
	return nil
}

// withoutWrappers mirrors withoutWrappers: parentheses, casts and non-null assertions do not change which function is
// called.
func withoutWrappers(expression *ast.Node) *ast.Node {
	for {
		switch expression.Kind {
		case ast.KindParenthesizedExpression, ast.KindAsExpression, ast.KindNonNullExpression, ast.KindTypeAssertionExpression, ast.KindSatisfiesExpression:
			expression = expression.Expression()
		default:
			return expression
		}
	}
}

// calleeNames mirrors calleeNames: the names along a call's receiver chain, base first.
func calleeNames(call *ast.Node) []string {
	var reversed []string
	receiver := withoutWrappers(call.Expression())
	for receiver.Kind == ast.KindPropertyAccessExpression {
		reversed = append(reversed, receiver.Name().Text())
		receiver = withoutWrappers(receiver.Expression())
	}
	switch receiver.Kind {
	case ast.KindIdentifier:
		reversed = append(reversed, receiver.Text())
	case ast.KindThisKeyword:
		reversed = append(reversed, "this")
	}
	names := make([]string, len(reversed))
	for index, name := range reversed {
		names[len(reversed)-1-index] = name
	}
	return names
}

// lastName is names.at(-1) ?? ”.
func lastName(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return names[len(names)-1]
}

// nameAt is names[index] ?? ”.
func nameAt(names []string, index int) string {
	if index < len(names) {
		return names[index]
	}
	return ""
}

// isLoggerReceiver is `loggerNames.has(base) || (base === 'this' && /^_?(?:logger|log)$/i.test(owner ?? ”))`.
func isLoggerReceiver(names []string) bool {
	if len(names) == 0 {
		return false
	}
	return loggerNames[names[0]] || (names[0] == "this" && javaScriptMatch(thisLoggerName, nameAt(names, 1)))
}

// isLoggingCall mirrors isLoggingCall for a statement or a call expression.
func isLoggingCall(statement *ast.Node) bool {
	call := statement
	if statement.Kind != ast.KindCallExpression {
		call = callOf(statement)
	}
	if call == nil {
		return false
	}
	names := calleeNames(call)
	return loggingMethods[lastName(names)] && isLoggerReceiver(names)
}

// isCleanupCall mirrors isCleanupCall.
func isCleanupCall(statement *ast.Node) bool {
	call := callOf(statement)
	return call != nil && cleanupMethods[lastName(calleeNames(call))]
}

// hasCommentsAt is `ts.getLeadingCommentRanges(text, position)?.length || ts.getTrailingCommentRanges(text,
// position)?.length`.
func hasCommentsAt(context *rule.Context, position int) bool {
	return hasLeadingComments(context, position) || hasTrailingComments(context, position)
}

func hasLeadingComments(context *rule.Context, position int) bool {
	for range scanner.GetLeadingCommentRanges(nil, context.Text, position) {
		return true
	}
	return false
}

func hasTrailingComments(context *rule.Context, position int) bool {
	for range scanner.GetTrailingCommentRanges(nil, context.Text, position) {
		return true
	}
	return false
}

// hasComment mirrors hasComment: comments can follow the opening brace or any statement, on the same line or the
// next.
func hasComment(context *rule.Context, block *ast.Node) bool {
	if hasCommentsAt(context, context.Start(block)+1) {
		return true
	}
	for _, statement := range statementsOf(block) {
		if hasCommentsAt(context, statement.End()) {
			return true
		}
	}
	return false
}

// insideCleanupPath mirrors insideCleanupPath: a failed cleanup in a finally or catch block must not hide the error
// that is already propagating.
func insideCleanupPath(node *ast.Node) bool {
	child := node
	for parent := parentOf(node); parent != nil; child, parent = parent, parentOf(parent) {
		if ast.IsFunctionLike(parent) {
			return false
		}
		if parent.Kind == ast.KindCatchClause {
			return true
		}
		if parent.Kind == ast.KindTryStatement && parent.AsTryStatement().FinallyBlock == child {
			return true
		}
	}
	return false
}

// nextStatement mirrors nextStatement; a statement missing from its parent's list reads statements[0], as in
// JavaScript.
func nextStatement(statement *ast.Node) *ast.Node {
	parent := parentOf(statement)
	if !isBlockOrSourceFile(parent) {
		return nil
	}
	statements := statementsOf(parent)
	return elementAt(statements, indexOf(statements, statement)+1)
}

// messageText mirrors messageText: the string literals of a call, joined by spaces.
func messageText(call *ast.Node) string {
	var parts []string
	walkNodes(call, func(node *ast.Node) bool {
		if ast.IsStringLiteralLike(node) || ast.IsTemplateLiteralToken(node) {
			parts = append(parts, node.Text())
		}
		return false
	})
	return strings.Join(parts, " ")
}

// logExplainsFallback mirrors logExplainsFallback: `logger.warn('refresh failed, the existing token will continue to
// work')` explains the fallback like a comment.
func logExplainsFallback(statements []*ast.Node) bool {
	for _, statement := range statements {
		if call := callOf(statement); call != nil && javaScriptMatch(fallbackWording, messageText(call)) {
			return true
		}
	}
	return false
}

// hasExplanatoryLeadingComment mirrors hasExplanatoryLeadingComment.
func hasExplanatoryLeadingComment(context *rule.Context, position int) bool {
	for commentRange := range scanner.GetLeadingCommentRanges(nil, context.Text, position) {
		if javaScriptMatch(explanatoryWords, context.Text[commentRange.Pos():commentRange.End()]) {
			return true
		}
	}
	return false
}

// reportsFailure mirrors reportsFailure.
func reportsFailure(statement *ast.Node) bool {
	if statement.Kind == ast.KindBlock {
		statements := statementsOf(statement)
		return len(statements) == 1 && reportsFailure(statements[0])
	}
	if statement.Kind == ast.KindThrowStatement {
		return true
	}
	if statement.Kind != ast.KindReturnStatement || unreparse(statement.Expression()) == nil {
		return false
	}
	result := withoutWrappers(unreparse(statement.Expression()))
	if result.Kind == ast.KindFalseKeyword {
		return true
	}
	if result.Kind != ast.KindCallExpression || strings.Join(calleeNames(result), ".") != "Response.json" {
		return false
	}
	options := elementAt(argumentsOf(result), 1)
	if options == nil || options.Kind != ast.KindObjectLiteralExpression {
		return false
	}
	status := last(options.AsObjectLiteralExpression().Properties.Nodes)
	if status == nil || status.Kind != ast.KindPropertyAssignment {
		return false
	}
	name := status.Name()
	initializer := unreparse(status.Initializer())
	return name.Kind == ast.KindIdentifier && name.Text() == "status" &&
		initializer.Kind == ast.KindNumericLiteral && javaScriptMatch(failureStatus, initializer.Text())
}
