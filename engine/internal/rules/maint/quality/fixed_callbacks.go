package quality

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const replaceCallbackReason = "String replace calls this function and passes the match, then each capture group of the expression, in a fixed order. No call site in the project can mix them up."

var replaceMethods = jskit.NewSet("replace", "replaceAll")

// fixedCallbackContext is the reason for a callback whose arguments the called function lists itself, or "".
func fixedCallbackContext(node *ast.Node) string {
	if isReplaceCallback(node) {
		return replaceCallbackReason
	}
	return ""
}

// isReplaceCallback is for `text.replace(/(\d+)-(\d+)/, (match, year, month) => ...)`. Only a string method takes a
// regular expression literal and a function, so the receiver needs no type.
func isReplaceCallback(node *ast.Node) bool {
	call := tsx.Parent(node)
	if !isInlineFunction(node) || !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) {
		return false
	}
	arguments := tsx.Arguments(call)
	return replaceMethods.Has(call.Expression().Name().Text()) && len(arguments) == 2 && arguments[1] == node &&
		ast.IsRegularExpressionLiteral(arguments[0])
}
