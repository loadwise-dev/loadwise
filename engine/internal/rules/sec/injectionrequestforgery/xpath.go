// Port of lib/security/injection/xpath.ts.
// `xpath-injection`: request data concatenated into the expression text of the `xpath` package, which
// lets a caller rewrite the predicate (`' or '1'='1`) and read other nodes of the document.
package injectionrequestforgery

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// XpathNamespace is the `import * as` namespace of xpath.ts (its `checks` export). See SqlNamespace for the name.
var XpathNamespace model.SecurityCheckModule

// ruleId of xpath.ts.
const xpathRuleId = "xpath-injection"

// Exports of `xpath` whose first argument is an XPath expression.
var expressionFunctions = stringSet([]string{"select", "select1", "evaluate", "parse"})

// `xpath.parse(text).select({ node, variables })` runs an already parsed expression; `parse` was
// the sink. The parsed expression may be stored first: `const query = xpath.parse(text);`.
func isParsedExpression(receiver *ast.Node, context *model.SecurityRuleContext) bool {
	bare := skipOuterExpressions(receiver)
	value := bare
	if ast.IsIdentifier(bare) {
		value = injection.InitializerOf(bare, context.Checker)
	}
	if value == nil || !ast.IsCallExpression(value) {
		return false
	}
	callee := skipOuterExpressions(value.Expression())
	if ast.IsIdentifier(callee) {
		return callee.Text() == "parse"
	}
	return injection.MethodName(value) == "parse"
}

// xpathCheck is `check` of xpath.ts.
func xpathCheck(call *ast.Node, context *model.SecurityRuleContext) {
	expression := astkit.RawArgument(call, 0)
	if expression == nil || ast.IsStringLiteralLike(expression) || ast.IsSpreadElement(expression) {
		return
	}
	callee := skipOuterExpressions(call.Expression())
	if ast.IsPropertyAccessExpression(callee) && !expressionFunctions[callee.Name().Text()] {
		return
	}
	if ast.IsPropertyAccessExpression(callee) && isParsedExpression(callee.Expression(), context) {
		return
	}
	library := context.LibraryCall(call)
	name := injection.CalledExport(library)
	if libraryModule(library) != "xpath" || name == "" || !expressionFunctions[name] {
		return
	}
	trace := context.Taint.Trace(expression, model.SinkKindXpath, nil)
	if trace == nil {
		return
	}
	injection.ReportTraced(
		context,
		expression,
		xpathRuleId,
		"XPath expression includes request data"+injection.SourceSuffix(trace)+", risking XPath injection. Pass the value as an XPath variable or match it against an allowlist.",
		trace,
		nil,
	)
}
