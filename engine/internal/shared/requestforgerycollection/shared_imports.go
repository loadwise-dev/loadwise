package requestforgerycollection

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// Small adapters for the names the TypeScript files import from './shared.js' and '../taint/guards.js'. They only fill
// in JavaScript's default and missing arguments.

// strip is `stripExpression as strip` of bindings.ts.
func strip(node *ast.Node) *ast.Node {
	return securitybindings.StripExpression(node)
}

// pathCall is pathCall of shared.ts, which answers false for an undefined node.
func pathCall(node *ast.Node, method string, context *model.SecurityRuleContext) bool {
	return node != nil && queryloopsguard.PathCall(node, method, context)
}

// isReassigned is isReassigned of guards.ts with its default `properties = false` and no `before`.
func isReassigned(scope *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	return taintpath.IsReassigned(scope, symbol, typeChecker, false, nil)
}

// nodeAt is `list[index]` (call.arguments, statements), nil where JavaScript gives undefined.
func nodeAt(nodes []*ast.Node, index int) *ast.Node {
	if index < 0 || index >= len(nodes) {
		return nil
	}
	return nodes[index]
}
