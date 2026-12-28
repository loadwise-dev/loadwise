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

// strip removes the wrappers around an expression.
func strip(node *ast.Node) *ast.Node {
	return securitybindings.StripExpression(node)
}

// pathCall answers false for a nil node.
func pathCall(node *ast.Node, method string, context *model.SecurityRuleContext) bool {
	return node != nil && queryloopsguard.PathCall(node, method, context)
}

// isReassigned reports reassignment of the binding itself, not of its properties, anywhere in the file.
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
