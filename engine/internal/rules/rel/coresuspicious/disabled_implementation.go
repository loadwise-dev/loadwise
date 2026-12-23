package coresuspicious

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource2"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A disabled method can retain its implementation or its usual result logging.
// Keep nested exits and any work after an unsupported-operation throw visible.
func disabledImplementation(block *ast.Node, statements []*ast.Node, run *unreachableRunResult) bool {
	if !ast.IsBlock(block) || !isKind(tsx.Parent(block), ast.KindMethodDeclaration) {
		return false
	}
	switch run.exit.Kind {
	case ast.KindReturnStatement:
		if run.exit != statements[1] || expressionOf(run.exit) != nil || !ast.IsExpressionStatement(statements[0]) {
			return false
		}
		call := expressionOf(statements[0])
		return ast.IsCallExpression(call) && !ast.IsOptionalChain(call) && len(tsx.Arguments(call)) == 0 &&
			ast.IsPropertyAccessExpression(call.Expression()) && isIdentifierNamed(call.Expression().Name(), "notImplemented")
	case ast.KindThrowStatement:
		thrown := expressionOf(run.exit)
		if !isKind(thrown, ast.KindNewExpression) || !isIdentifierNamed(thrown.Expression(), "Error") {
			return false
		}
		message := elementAt(tsx.Arguments(thrown), 0)
		return isKind(message, ast.KindStringLiteral) && strings.Contains(strings.ToLower(message.Text()), "not supported") &&
			onlyLogsAndReturnsResult(run.unreachable)
	}
	return false
}

func onlyLogsAndReturnsResult(statements []*ast.Node) bool {
	if len(statements) != 2 || !ast.IsExpressionStatement(statements[0]) || !ast.IsReturnStatement(statements[1]) {
		return false
	}
	call, result := expressionOf(statements[0]), expressionOf(statements[1])
	if !ast.IsCallExpression(call) || !isLoggerReceiver(coreresource2.CalleeNames(call)) || !isKind(result, ast.KindIdentifier) {
		return false
	}
	args := tsx.Arguments(call)
	if len(args) != 2 || !isIdentifierNamed(args[1], result.Text()) {
		return false
	}
	if !ast.IsTemplateExpression(args[0]) {
		return ast.IsStringLiteralLike(args[0])
	}
	for _, span := range args[0].AsTemplateExpression().TemplateSpans.Nodes {
		if !ast.IsIdentifier(span.Expression()) {
			return false
		}
	}
	return true
}
