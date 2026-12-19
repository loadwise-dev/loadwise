// Port of lib/security/request-forgery/collection-gate.ts.
//
// A path built from a request value that an earlier check found in a collection the request does not
// supply (`registered.files.includes(name)`, `ALLOWED.has(name)`), with an exit when it is absent.
// The collection's entries are not checked here, so the finding stays visible with a reason.
package requestforgerycollection

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/queryloopsguard"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintpath"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const maxAliasDepth = 4

const CollectionGateReason = "The value is checked against a collection the request does not supply before this path is built. Confirm the collection holds only intended file names."

func isCheckedInCollection(condition *ast.Node, truth bool, value *ast.Node, context *model.SecurityRuleContext) bool {
	// `collection.includes(value) === false` is the same check as `!collection.includes(value)`.
	if ast.IsBinaryExpression(condition) {
		binary := condition.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		left := strip(tsx.Unreparse(binary.Left))
		right := strip(tsx.Unreparse(binary.Right))
		isFalse := right.Kind == ast.KindFalseKeyword
		if !isFalse ||
			(operator != ast.KindEqualsEqualsEqualsToken && operator != ast.KindExclamationEqualsEqualsToken) {
			return false
		}
		nextTruth := truth
		if operator == ast.KindEqualsEqualsEqualsToken {
			nextTruth = !truth
		}
		return isCheckedInCollection(left, nextTruth, value, context)
	}
	found := secmisc.RequestTargetHelpersMethodCall(condition, "includes")
	if found == nil {
		found = secmisc.RequestTargetHelpersMethodCall(condition, "has")
	}
	if !truth || found == nil || !queryloopsguard.SameReference(nodeAt(tsx.Arguments(found.Call), 0), value, context.Checker) {
		return false
	}
	return context.Taint.Trace(found.Receiver, model.SinkKindPath, nil) == nil
}

// Every request value in the path, or the const it was copied from, passes such a check.
func isGatedValue(sink *ast.Node, value *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	if taintpath.IsGuardedByCondition(sink, func(condition *ast.Node, truth bool) bool {
		return isCheckedInCollection(strip(condition), truth, value, context)
	}) {
		return true
	}
	identifier := strip(value)
	var initializer *ast.Node
	if depth < maxAliasDepth && ast.IsIdentifier(identifier) {
		initializer = sharedmisc.ConstInitializer(identifier, context.Checker)
	}
	if initializer != nil {
		return isGatedExpression(sink, initializer, context, depth+1)
	}
	return false
}

func isGatedExpression(sink *ast.Node, expression *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	inputs := []*ast.Node{}
	for _, value := range queryloopsguard.ReferencedValues(expression) {
		if context.Taint.Trace(value, model.SinkKindPath, nil) != nil {
			inputs = append(inputs, value)
		}
	}
	if len(inputs) == 0 {
		return false
	}
	for _, value := range inputs {
		if !isGatedValue(sink, value, context, depth) {
			return false
		}
	}
	return true
}

func IsCollectionGated(sink *ast.Node, expression *ast.Node, context *model.SecurityRuleContext) bool {
	return isGatedExpression(sink, expression, context, 0)
}
