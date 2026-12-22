// Port of lib/reliability/swallowed-error-helpers.ts.
package coreresource2

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// LoggerNames and CleanupMethods are only tested for membership.
var LoggerNames = map[string]bool{"console": true, "logger": true, "log": true}

var loggingMethods = map[string]bool{"log": true, "info": true, "warn": true, "error": true, "debug": true, "trace": true, "fatal": true, "dir": true, "table": true}

var CleanupMethods = map[string]bool{
	"close":      true,
	"destroy":    true,
	"release":    true,
	"rollback":   true,
	"disconnect": true,
	"end":        true,
	"unlink":     true,
	"rm":         true,
	"kill":       true,
}

var thisLoggerName = jsre.MustCompile(`^_?(?:logger|log)$`, "i")
var failureStatus = jsre.MustCompile(`^[45]\d\d$`, "")

// Returns nil where the TS returns undefined.
func CallOf(statement *ast.Node) *ast.Node {
	if statement.Kind != ast.KindExpressionStatement {
		return nil
	}
	expression := expressionOf(statement)
	if expression.Kind == ast.KindAwaitExpression {
		expression = expressionOf(expression)
	}
	if expression.Kind == ast.KindCallExpression {
		return expression
	}
	return nil
}

// Parentheses, casts and non-null assertions do not change which function is called.
func WithoutWrappers(expression *ast.Node) *ast.Node {
	for {
		switch expression.Kind {
		case ast.KindParenthesizedExpression, ast.KindAsExpression, ast.KindNonNullExpression, ast.KindTypeAssertionExpression, ast.KindSatisfiesExpression:
			expression = expression.Expression()
		default:
			return expression
		}
	}
}

// Names along a call's receiver chain, base first: `this.logger.warn(...)` gives ['this', 'logger',
// 'warn'].
func CalleeNames(call *ast.Node) []string {
	reversed := []string{}
	receiver := WithoutWrappers(call.Expression())
	for receiver.Kind == ast.KindPropertyAccessExpression {
		reversed = append(reversed, receiver.Name().Text())
		receiver = WithoutWrappers(receiver.Expression())
	}
	switch receiver.Kind {
	case ast.KindIdentifier:
		reversed = append(reversed, receiver.Text())
	case ast.KindThisKeyword:
		reversed = append(reversed, "this")
	}
	slices.Reverse(reversed)
	return reversed
}

// statement is a Statement or a CallExpression.
func IsLoggingCall(statement *ast.Node) bool {
	call := statement
	if statement.Kind != ast.KindCallExpression {
		call = CallOf(statement)
	}
	if call == nil {
		return false
	}
	names := CalleeNames(call)
	method := lastName(names)
	if !loggingMethods[method] {
		return false
	}
	owner := ""
	if len(names) > 1 {
		owner = names[1]
	}
	return len(names) > 0 && (LoggerNames[names[0]] || (names[0] == "this" && thisLoggerName.Test(owner)))
}

func IsCleanupCall(statement *ast.Node) bool {
	call := CallOf(statement)
	return call != nil && CleanupMethods[lastName(CalleeNames(call))]
}

// hasCommentsAt is `ts.getLeadingCommentRanges(text, position)?.length || ts.getTrailingCommentRanges(text,
// position)?.length`.
func hasCommentsAt(text string, position int) bool {
	for range scanner.GetLeadingCommentRanges(nil, text, position) {
		return true
	}
	for range scanner.GetTrailingCommentRanges(nil, text, position) {
		return true
	}
	return false
}

// Comments can follow the opening brace or any statement, on the same line or the next.
func HasComment(sourceFile *ast.SourceFile, block *ast.Node) bool {
	text := sourceFile.Text()
	if hasCommentsAt(text, tsx.Start(sourceFile, block)+1) {
		return true
	}
	for _, statement := range statementsOf(block) {
		if hasCommentsAt(text, statement.End()) {
			return true
		}
	}
	return false
}

// A failed cleanup in a finally or catch block must not hide the error that is already propagating.
func InsideCleanupPath(node *ast.Node) bool {
	child := node
	for parent := parentOf(node); parent != nil; child, parent = parent, parentOf(parent) {
		if ast.IsFunctionLike(parent) {
			return false
		}
		if parent.Kind == ast.KindCatchClause || (parent.Kind == ast.KindTryStatement && parent.AsTryStatement().FinallyBlock == child) {
			return true
		}
	}
	return false
}

// Returns nil where the TS returns undefined.
func NextStatement(statement *ast.Node) *ast.Node {
	parent := parentOf(statement)
	if !isBlockOrSourceFile(parent) {
		return nil
	}
	statements := statementsOf(parent)
	return elementAt(statements, indexOf(statements, statement)+1)
}

var FallbackWording = jsre.MustCompile(`\b(?:continu|without\b|will recover|fall(?:ing|s)? ?back|skipp|best[- ]effort|ignor|non[- ]blocking|will retry|waiting for|deferred\b[^.\n]*\bto (?:the )?\w+ job\b)`, "i")

func MessageText(call *ast.Node) string {
	parts := []string{}
	relmisc.WalkNodes(call, func(node *ast.Node) bool {
		if ast.IsStringLiteralLike(node) || ast.IsTemplateLiteralToken(node) {
			parts = append(parts, node.Text())
		}
		return false
	}, nil)
	return strings.Join(parts, " ")
}

// `logger.warn('refresh failed, the existing token will continue to work')` explains the fallback
// like a comment.
func LogExplainsFallback(statements []*ast.Node) bool {
	return slices.ContainsFunc(statements, func(statement *ast.Node) bool {
		call := CallOf(statement)
		return call != nil && FallbackWording.Test(MessageText(call))
	})
}

var explanatoryComment = jsre.MustCompile(`\b(?:error|errors|exception|exceptions|fails?|failed|failing|failure|failures|throw|throws|thrown|reject|rejects|rejected|safe|ignore|ignored|ignoring|fall back|fallback|optional|best[- ]effort|non[- ]blocking|without blocking|never block|retry|retries|swallow|swallowed|expected|benign|harmless|no[- ]?op|will recover|defaults?|missing|continu\w*|skipp\w*|lint|eslint|loadwise)\b`, "i")

// pos is a UTF-8 byte offset.
func HasExplanatoryLeadingComment(sourceFile *ast.SourceFile, pos int) bool {
	text := sourceFile.Text()
	for commentRange := range scanner.GetLeadingCommentRanges(nil, text, pos) {
		if explanatoryComment.Test(text[commentRange.Pos():commentRange.End()]) {
			return true
		}
	}
	return false
}

const Advice = " The failure is hidden from the caller, so the code carries on as if it had succeeded. Rethrow, return an error value, record a failure status, or add a comment saying why ignoring the error is safe."

func ReportsFailure(statement *ast.Node) bool {
	if statement.Kind == ast.KindBlock {
		statements := statementsOf(statement)
		return len(statements) == 1 && ReportsFailure(statements[0])
	}
	if statement.Kind == ast.KindThrowStatement {
		return true
	}
	if statement.Kind != ast.KindReturnStatement || expressionOf(statement) == nil {
		return false
	}
	result := WithoutWrappers(expressionOf(statement))
	if result.Kind == ast.KindFalseKeyword {
		return true
	}
	if result.Kind != ast.KindCallExpression || strings.Join(CalleeNames(result), ".") != "Response.json" {
		return false
	}
	options := astkit.Argument(result, 1)
	if options == nil || options.Kind != ast.KindObjectLiteralExpression {
		return false
	}
	status := lastNode(options.Properties())
	if status == nil || status.Kind != ast.KindPropertyAssignment {
		return false
	}
	name := status.Name()
	initializer := tsx.Unreparse(status.Initializer())
	return name.Kind == ast.KindIdentifier && name.Text() == "status" &&
		initializer.Kind == ast.KindNumericLiteral && failureStatus.Test(initializer.Text())
}
