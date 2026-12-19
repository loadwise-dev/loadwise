// Port of lib/performance/collections/collections.ts.

package orm

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/collectionscollection"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormcartesian2"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormprisma"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// The bound `indexOf()` is compared with when the comparison only asks whether the value is present. The second
// result is false where TypeScript returns undefined.
func membershipBound(operator ast.Kind) (string, bool) {
	switch operator {
	case ast.KindEqualsEqualsEqualsToken, ast.KindExclamationEqualsEqualsToken, ast.KindEqualsEqualsToken,
		ast.KindExclamationEqualsToken, ast.KindGreaterThanToken:
		return "-1", true
	case ast.KindGreaterThanEqualsToken, ast.KindLessThanToken:
		return "0", true
	}
	return "", false
}

// `values.indexOf(value) !== -1` and its variants only ask whether the value is present, so a Set
// answers them; a position that is read or stored has no Set equivalent.
func isMembershipTest(call *ast.Node, context *rule.Context) bool {
	comparison := tsx.Parent(call)
	if comparison == nil || !ast.IsBinaryExpression(comparison) {
		return false
	}
	binary := comparison.AsBinaryExpression()
	if tsx.Unreparse(binary.Left) != call {
		return false
	}
	bound, bounded := membershipBound(binary.OperatorToken.Kind)
	return bounded && context.NodeText(tsx.Unreparse(binary.Right)) == bound
}

func CheckCollectionCall(context *rule.Context, call *ast.Node) {
	if !coresyntaxast.IsMemberCall(call) || ast.IsOptionalChain(call) {
		return
	}
	switch tsx.Unreparse(call.Expression()).Name().Text() {
	case "filter":
		var predicate *ast.Node
		if arguments := tsx.Arguments(call); len(arguments) > 0 {
			predicate = collections.SyncCallback(arguments[0])
		}
		ormprisma.CheckFilterExistence(call, context, predicate)
	case "has", "get":
		collectionscollection.CheckRebuiltLookup(call, context)
	case "find", "findIndex":
		collectionscollection.CheckFind(call, context)
	case "includes":
		collectionscollection.CheckMembership(call, context)
	case "indexOf":
		if isMembershipTest(call, context) {
			collectionscollection.CheckMembership(call, context)
		}
	case "reduce", "reduceRight":
		collectionscollection.CheckReducer(call, context)
	case "shift":
		ormcartesian2.CheckArrayDrain(context, call)
	}
}
