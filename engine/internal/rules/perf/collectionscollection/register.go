package collectionscollection

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	unitID        = "R-perf-collections-collection"
	findRuleID    = "array-repeated-find"
	reduceRuleID  = "reduce-copy-accumulator"
	rebuildRuleID = "rebuild-lookup-in-loop"
)

func init() {
	rule.Register(rule.Entry{
		Hook:  perf.HookCall,
		Name:  "collections/collections#checkCollectionCall",
		Unit:  unitID,
		Rules: []string{findRuleID, membershipRuleID, rebuildRuleID, reduceRuleID},
		Node:  checkCollectionCall,
	}, rule.Entry{
		Hook:  perf.HookAssignment,
		Name:  "collections/collections#checkCollectionAssignment",
		Unit:  unitID,
		Rules: []string{"loop-copy-accumulator"},
		Node:  func(context *rule.Context, assignment *ast.Node) { CheckCollectionAssignment(assignment, context) },
	})
}

// The bound indexOf() is compared with when the comparison only asks whether the value is present.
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

// A position that is read or stored has no Set equivalent.
func isMembershipTest(call *ast.Node, context *rule.Context) bool {
	comparison := tsx.Parent(call)
	if !ast.IsBinaryExpression(comparison) || tsx.Unreparse(comparison.AsBinaryExpression().Left) != call {
		return false
	}
	binary := comparison.AsBinaryExpression()
	bound, bounded := membershipBound(binary.OperatorToken.Kind)
	return bounded && context.NodeText(tsx.Unreparse(binary.Right)) == bound
}

// Only this unit's branches of the collection checks. The full dispatcher belongs to O-perf-orm,
// which itself imports this package.
func checkCollectionCall(context *rule.Context, call *ast.Node) {
	if !coresyntaxast.IsMemberCall(call) || ast.IsOptionalChain(call) {
		return
	}
	switch method := tsx.Unreparse(call.Expression()).Name().Text(); method {
	case "has", "get":
		if !context.Scan.SkipRules[rebuildRuleID] {
			CheckRebuiltLookup(call, context)
		}
	case "find", "findIndex":
		if !context.Scan.SkipRules[findRuleID] {
			CheckFind(call, context)
		}
	case "includes", "indexOf":
		if !context.Scan.SkipRules[membershipRuleID] && (method == "includes" || isMembershipTest(call, context)) {
			CheckMembership(call, context)
		}
	case "reduce", "reduceRight":
		if !context.Scan.SkipRules[reduceRuleID] {
			CheckReducer(call, context)
		}
	}
}
