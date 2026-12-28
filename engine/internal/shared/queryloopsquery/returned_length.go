package queryloopsquery

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// identifierCounts is the WeakMap<Block, Map<string, number>> of the TS. The tally is a pure function of the block, so
// the memo may compute it twice.
var identifierCounts rule.Memo[*ast.Node, map[string]int]

// SingleUseInBlock requires one declaration and just one use of the name.
func SingleUseInBlock(block *ast.Node, name string) bool {
	// Include closures and shorthand object properties. A same-spelled identifier in another scope
	// can only prevent a suggestion. Count once per block to avoid rescans for consecutive queries.
	counts := identifierCounts.Get(block, func() map[string]int {
		tally := map[string]int{}
		var count func(node *ast.Node)
		count = func(node *ast.Node) {
			if ast.IsIdentifier(node) {
				tally[node.Text()]++
			}
			tsx.ForEachChild(node, count)
		}
		count(block)
		return tally
	})
	_, hasEval := counts["eval"]
	return counts[name] == 2 && !hasEval
}

// Only a local const used solely by the final return can be replaced by a
// count. An earlier closure can still capture the array.
func ReturnedLength(declaration *ast.Node) *ast.Node {
	if !ast.IsIdentifier(declaration.Name()) || tsx.DeclaredType(declaration) != nil ||
		!coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return nil
	}
	statement := declaration.Parent.Parent
	block := statement.Parent
	if !ast.IsVariableStatement(statement) || !ast.IsBlock(block) {
		return nil
	}
	statements := block.Statements()
	if len(statements) < 2 || statements[len(statements)-2] != statement {
		return nil
	}
	last := statements[len(statements)-1]
	if !ast.IsReturnStatement(last) || last.Expression() == nil {
		return nil
	}
	access := ast.SkipOuterExpressions(last.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(access) || access.Name().Text() != "length" {
		return nil
	}
	value := tsx.Unreparse(access.Expression())
	if !ast.IsIdentifier(value) || value.Text() != declaration.Name().Text() || !SingleUseInBlock(block, value.Text()) {
		return nil
	}
	return access.Name()
}
