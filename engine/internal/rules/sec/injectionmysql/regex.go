// Port of lib/security/injection/regex.ts.
// `regex-from-input`: request text compiled as a regular expression, by `RegExp`, by a string
// method that converts its argument to a pattern, or as a MongoDB `$regex` operand.
package injectionmysql

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ruleId of regex.ts.
const regexRuleId = "regex-from-input"

// regexConstructors of regex.ts.
var regexConstructors = map[string]bool{"RegExp": true}
var patternMethods = map[string]bool{"match": true, "matchAll": true, "search": true}

// message of regex.ts.
func regexMessage(label string) string {
	return "This regular expression is built from `" + label + "`; a crafted pattern can block the event loop (ReDoS) or match more than intended. Escape the input before building the pattern or use a literal comparison."
}

// reportPattern: pattern may be nil (undefined).
func reportPattern(pattern *ast.Node, context *model.SecurityRuleContext) {
	if pattern == nil || ast.IsSpreadElement(pattern) || ast.IsStringLiteralLike(pattern) {
		return
	}
	trace := context.Taint.Trace(pattern, model.SinkKindRegex, nil)
	if trace == nil {
		return
	}
	injection.ReportTraced(context, pattern, regexRuleId, regexMessage(trace.Label), trace, nil)
}

// stringMethod is the `{ receiver, method }` of stringMethodCall.
type stringMethod struct {
	receiver *ast.Node
	method   string
}

// `text.search(...)` and `text['search'](...)` call the same method.
func stringMethodCall(call *ast.Node) *stringMethod {
	callee := skipOuterExpressions(tsx.Unreparse(call.Expression()))
	if ast.IsPropertyAccessExpression(callee) {
		return &stringMethod{receiver: tsx.Unreparse(callee.Expression()), method: callee.Name().Text()}
	}
	if !ast.IsElementAccessExpression(callee) {
		return nil
	}
	key := skipOuterExpressions(tsx.Unreparse(callee.AsElementAccessExpression().ArgumentExpression))
	if key != nil && ast.IsStringLiteralLike(key) {
		return &stringMethod{receiver: tsx.Unreparse(callee.Expression()), method: key.Text()}
	}
	return nil
}

// A union such as `string | RegExp` can still be compiled as a pattern when it holds a string.
func canBeString(typ *checker.Type) bool {
	if typ.Flags()&(checker.TypeFlagsStringLike|checker.TypeFlagsAny|checker.TypeFlagsUnknown) != 0 {
		return true
	}
	if !typ.IsUnion() {
		return false
	}
	for _, member := range typ.Types() {
		if canBeString(member) {
			return true
		}
	}
	return false
}

// A string receiver, or an untyped one that is request data: parsed request data has no `match` or
// `search` method other than the string ones, while a search client such as `index.search(q)` is
// not request data.
func isStringReceiver(receiver *ast.Node, context *model.SecurityRuleContext) bool {
	typ := context.Checker.GetTypeAtLocation(receiver)
	flags := typ.Flags()
	if flags&checker.TypeFlagsStringLike != 0 {
		return true
	}
	if typ.IsUnion() {
		for _, member := range typ.Types() {
			if member.Flags()&checker.TypeFlagsStringLike != 0 {
				return true
			}
		}
	}
	return flags&(checker.TypeFlagsAny|checker.TypeFlagsUnknown) != 0 &&
		context.Taint.Trace(receiver, model.SinkKindRegexSubject, nil) != nil
}

// RegexCheckCall is checkCall of regex.ts (node is a CallExpression or NewExpression).
func RegexCheckCall(node *ast.Node, context *model.SecurityRuleContext) {
	callee := skipOuterExpressions(tsx.Unreparse(node.Expression()))
	if injection.IsGlobalName(callee, regexConstructors, context.Checker) || isGlobalThisRegExp(callee, context) {
		reportPattern(astkit.Argument(node, 0), context)
		return
	}
	if !ast.IsCallExpression(node) {
		return
	}
	stringCall := stringMethodCall(node)
	if stringCall == nil || !patternMethods[stringCall.method] {
		return
	}
	pattern := astkit.Argument(node, 0)
	if pattern == nil {
		return
	}
	if !isStringReceiver(stringCall.receiver, context) {
		return
	}
	// A RegExp object built elsewhere is reported where it is built.
	if !canBeString(context.Checker.GetTypeAtLocation(pattern)) {
		return
	}
	reportPattern(pattern, context)
}

// isGlobalThisRegExp is `(isPropertyAccess(callee) || isElementAccess(callee)) && staticMemberName(callee) ===
// 'RegExp' && isUnshadowedGlobal(skipOuterExpressions(callee.expression), 'globalThis', checker)`.
func isGlobalThisRegExp(callee *ast.Node, context *model.SecurityRuleContext) bool {
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	name, ok := coresyntaxast.StaticMemberName(callee)
	if !ok || name != "RegExp" {
		return false
	}
	return coresyntaxast.IsUnshadowedGlobal(skipOuterExpressions(tsx.Unreparse(callee.Expression())), "globalThis", context.Checker)
}

// The decoded name of a static property key: `$regex`, `'$regex'` and `['$regex']`. ok is false for undefined.
func staticKeyName(name *ast.Node) (text string, ok bool) {
	if ast.IsComputedPropertyName(name) {
		key := skipOuterExpressions(tsx.Unreparse(name.Expression()))
		if key != nil && ast.IsStringLiteralLike(key) {
			return key.Text(), true
		}
		return "", false
	}
	if ast.IsIdentifier(name) || ast.IsStringLiteralLike(name) {
		return name.Text(), true
	}
	return "", false
}

// CheckRegexOperator is checkRegexOperator of regex.ts (property is a PropertyAssignment or ShorthandPropertyAssignment).
func CheckRegexOperator(property *ast.Node, context *model.SecurityRuleContext) {
	name, ok := staticKeyName(property.Name())
	if !ok || name != "$regex" {
		return
	}
	if ast.IsShorthandPropertyAssignment(property) {
		reportPattern(property.Name(), context)
		return
	}
	reportPattern(tsx.Unreparse(property.Initializer()), context)
}
