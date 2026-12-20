// Port of lib/reliability/signal-aliases.ts.
// What a stable local still denotes at a given source position: a `const` or a `let` that is never written again,
// followed through its initializer up to the expression the binding was created from.
package coreboundary

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// A `const` or a `let` never written again still stands for the value it was initialized with. `before` limits the
// check to the writes that already happened at that source position.
// UnwrapStableAlias ports unwrapStableAlias; before is the optional position (nil when undefined).
func UnwrapStableAlias(expression *ast.Node, typeChecker *checker.Checker, before *int) *ast.Node {
	sourceFile := ast.GetSourceFileOfNode(expression)
	seen := jskit.NewSet[*ast.Node]()
	current := skipOuterExpressions(expression)
	for ast.IsIdentifier(current) {
		symbol := typeChecker.GetSymbolAtLocation(current)
		var declaration *ast.Node
		if symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if declaration == nil || ast.GetSourceFileOfNode(declaration) != sourceFile || seen.Has(declaration) {
			break
		}
		seen.Add(declaration)
		if ast.IsVariableDeclaration(declaration) &&
			declaration.Initializer() != nil &&
			(coresyntaxast.IsConstDeclaration(declaration) || (symbol != nil && !taintpath.IsReassigned(sourceFile.AsNode(), symbol, typeChecker, false, before))) {
			current = skipOuterExpressions(declaration.Initializer())
			continue
		}
		break
	}
	return current
}
