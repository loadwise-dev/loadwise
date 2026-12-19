// Port of lib/reliability/signal-suspensions.ts.
package coreboundary

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// WalkSkippingFunctions ports walkSkippingFunctions.
func WalkSkippingFunctions(root *ast.Node, visit func(node *ast.Node)) {
	relmisc.WalkNodes(
		root,
		func(node *ast.Node) bool {
			if node == root || !ast.IsFunctionLike(node) {
				visit(node)
			}
			return false
		},
		func(node *ast.Node) bool { return node != root && ast.IsFunctionLike(node) },
	)
}

// Whether `node` runs every time `root` does: no branch, loop body, `catch`, `case` or right side of `&&`, `||` or `??`
// lies between them.
// RunsUnconditionally ports runsUnconditionally.
func RunsUnconditionally(node *ast.Node, root *ast.Node) bool {
	child, parent := node, tsx.Parent(node)
	for child != root && parent != nil {
		if ast.IsIfStatement(parent) && child != tsx.Unreparse(parent.AsIfStatement().Expression) {
			return false
		}
		if ast.IsConditionalExpression(parent) && child != tsx.Unreparse(parent.AsConditionalExpression().Condition) {
			return false
		}
		// The receiver runs even when an optional chain skips its computed key or call arguments.
		if ast.IsOptionalChain(parent) && child != expressionOf(parent) {
			return false
		}
		if ast.IsCaseClause(parent) || ast.IsDefaultClause(parent) || ast.IsCatchClause(parent) {
			return false
		}
		// A `do` body runs at least once, unless a `break` or `continue` cuts it short.
		if coresyntaxast.IsLoopStatement(parent) && child == parent.Statement() && !(ast.IsDoStatement(parent) && !jumps(child)) {
			return false
		}
		// The incrementor runs only after a pass of the body, so not at all when the loop runs zero times.
		if ast.IsForStatement(parent) && child == tsx.Unreparse(parent.AsForStatement().Incrementor) {
			return false
		}
		if ast.IsBinaryExpression(parent) &&
			child == tsx.Unreparse(parent.AsBinaryExpression().Right) &&
			isShortCircuit(parent.AsBinaryExpression().OperatorToken.Kind) {
			return false
		}
		child, parent = parent, tsx.Parent(parent)
	}
	return true
}

func jumps(statement *ast.Node) bool {
	found := false
	WalkSkippingFunctions(statement, func(node *ast.Node) {
		if (ast.IsBreakStatement(node) || ast.IsContinueStatement(node)) && jumpsOutside(node, statement) {
			found = true
		}
	})
	return found
}

func jumpsOutside(node *ast.Node, scope *ast.Node) bool {
	for target := tsx.Parent(node); target != nil && target.Pos() >= scope.Pos(); target = tsx.Parent(target) {
		if node.Label() != nil {
			if ast.IsLabeledStatement(target) && target.Label().Text() == node.Label().Text() {
				return false
			}
		} else if coresyntaxast.IsLoopStatement(target) || (ast.IsBreakStatement(node) && ast.IsSwitchStatement(target)) {
			return false
		}
		if target == scope {
			break
		}
	}
	return true
}

// Both branches must pause. The end of each branch's first pause also applies to reads within that branch.
func branchSuspensions(node *ast.Node) []Suspension {
	if !ast.IsIfStatement(node) || node.AsIfStatement().ElseStatement == nil {
		return nil
	}
	branches := []*ast.Node{node.AsIfStatement().ThenStatement, node.AsIfStatement().ElseStatement}
	scopes := [][]Suspension{}
	for _, branch := range branches {
		if jumps(branch) {
			scopes = append(scopes, nil)
		} else {
			scopes = append(scopes, FirstSuspension(branch))
		}
	}
	flattened := []Suspension{}
	for _, scope := range scopes {
		if len(scope) == 0 {
			return nil
		}
		flattened = append(flattened, scope...)
	}
	return flattened
}

// A catch can resume the callback without the pause if a preceding explicit throw reaches it.
func canSkipViaCatch(node *ast.Node, position int) bool {
	child, parent := node, tsx.Parent(node)
	for parent != nil && !ast.IsFunctionLike(parent) {
		if ast.IsTryStatement(parent) && parent.AsTryStatement().TryBlock == child && parent.AsTryStatement().CatchClause != nil {
			throwsBefore := false
			tryChild := child
			WalkSkippingFunctions(tryChild, func(candidate *ast.Node) {
				if candidate.End() <= position && ast.IsThrowStatement(candidate) && !IsCaughtWithin(candidate, tryChild) {
					throwsBefore = true
				}
			})
			if throwsBefore {
				return true
			}
		}
		child, parent = parent, tsx.Parent(parent)
	}
	return false
}

type Suspension struct {
	Scope *ast.Node
	End   int
}

// FirstSuspension ports firstSuspension.
func FirstSuspension(body *ast.Node) []Suspension {
	branchScopes := []Suspension{}
	earliest := 0
	hasEarliest := false
	WalkSkippingFunctions(body, func(node *ast.Node) {
		if !RunsUnconditionally(node, body) {
			return
		}
		end, hasEnd := 0, false
		if ast.IsAwaitExpression(node) {
			end, hasEnd = node.End(), true
		} else if ast.IsForOfStatement(node) && node.AsForInOrOfStatement().AwaitModifier != nil {
			end, hasEnd = node.Expression().End(), true
		} else {
			branches := branchSuspensions(node)
			if len(branches) > 0 {
				branchScopes = append(branchScopes, branches...)
				end, hasEnd = node.End(), true
			}
		}
		if hasEnd && (!hasEarliest || end < earliest) && !canSkipViaCatch(node, end) {
			earliest, hasEarliest = end, true
		}
	})
	if !hasEarliest {
		return []Suspension{}
	}
	return append([]Suspension{{Scope: body, End: earliest}}, branchScopes...)
}

// AfterSuspension ports afterSuspension.
func AfterSuspension(node *ast.Node, suspensions []Suspension) bool {
	for _, suspension := range suspensions {
		if node.Pos() >= suspension.End && node.End() <= suspension.Scope.End() {
			return true
		}
	}
	return false
}

// What a reactive read depends on: the getter, ref, rune or class field, plus the property of a Vue reactive object.
func isShortCircuit(kind ast.Kind) bool {
	return kind == ast.KindAmpersandAmpersandToken || kind == ast.KindBarBarToken || kind == ast.KindQuestionQuestionToken
}

// A `throw` inside a `try` block whose `catch` handles it does not leave the effect.
// IsCaughtWithin ports isCaughtWithin.
func IsCaughtWithin(exit *ast.Node, root *ast.Node) bool {
	child, parent := exit, tsx.Parent(exit)
	for parent != nil && child != root {
		if ast.IsTryStatement(parent) && parent.AsTryStatement().TryBlock == child && parent.AsTryStatement().CatchClause != nil {
			return true
		}
		child, parent = parent, tsx.Parent(parent)
	}
	return false
}
