// Package membership ports the array-repeated-membership code paths of lib/performance/collections/collections.ts
// checkCollectionCall and the modules it uses (collection-lookups, collection-bounds, collection-bindings,
// repeated, environment-list, collection-small-lists).
package membership

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookCall,
		Name: "collections/collections#checkCollectionCall",
		Unit: "T-perf-membership",
		// TODO(R-perf-collections): add the rule ids of the sibling branches as they are ported.
		Rules: []string{membershipRuleID},
		Node:  checkCollectionCall,
	})
}

// membershipBound is membershipBound: the bound `indexOf()` is compared with when the comparison only asks whether
// the value is present. The second result is false where TypeScript returns undefined.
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

// isMembershipTest is isMembershipTest: `values.indexOf(value) !== -1` and its variants only ask whether the value
// is present, so a Set answers them; a position that is read or stored has no Set equivalent.
func isMembershipTest(context *rule.Context, call *ast.Node) bool {
	comparison := call.Parent
	if comparison.Kind != ast.KindBinaryExpression || comparison.AsBinaryExpression().Left != call {
		return false
	}
	bound, bounded := membershipBound(comparison.AsBinaryExpression().OperatorToken.Kind)
	return bounded && context.NodeText(comparison.AsBinaryExpression().Right) == bound
}

// checkCollectionCall is checkCollectionCall.
func checkCollectionCall(context *rule.Context, call *ast.Node) {
	if !isMemberCall(call) || ast.IsOptionalChain(call) {
		return
	}
	switch call.Expression().Name().Text() {
	case "filter":
		// TODO(R-perf-collections): filter-for-existence — not ported (checkFilterExistence).
		return
	case "has", "get":
		// TODO(R-perf-collections): rebuild-lookup-in-loop — not ported (checkRebuiltLookup).
		return
	case "find", "findIndex":
		// TODO(R-perf-collections): array-repeated-find — not ported (checkFind).
		return
	case "includes":
		checkMembership(context, call)
	case "indexOf":
		if isMembershipTest(context, call) {
			checkMembership(context, call)
		}
	case "reduce", "reduceRight":
		// TODO(R-perf-collections): reduce-copy-accumulator — not ported (checkReducer).
		return
	case "shift":
		// TODO(R-perf-collections): array-shift-in-fifo-drain — not ported (checkArrayDrain).
		return
	}
}
