package quality

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const negativeTypeCaseReason = "This type test expects the assertion below to fail, so the suppressed error is the test itself."

var typeAssertionHelpers = jskit.SetOf("expectType", "expectTypeOf", "assertType")

// isNegativeTypeCase is a suppressed type assertion such as `expectType<Encoding>('text/plain')`.
func isNegativeTypeCase(source *ast.SourceFile, directive ast.CommentRange) bool {
	statement := suppressedNode(source, directive, ast.KindExpressionStatement)
	if statement == nil {
		return false
	}
	callee := statement.Expression()
	for ast.IsCallExpression(callee) || ast.IsPropertyAccessExpression(callee) {
		callee = callee.Expression()
	}
	return ast.IsIdentifier(callee) && typeAssertionHelpers[callee.Text()]
}
