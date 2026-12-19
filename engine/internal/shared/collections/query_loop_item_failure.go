// Port of lib/performance/query-loops/query-loop-item-failure.ts.
package collections

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

func IsBreakTarget(node *ast.Node) bool {
	return coresyntaxast.IsLoopStatement(node) || node.Kind == ast.KindSwitchStatement
}

// A break leaves the scanned loop unless its lexical target sits inside it.
func BreaksOutOf(statement *ast.Node, owner *ast.Node) bool {
	label := ""
	if statement.AsBreakStatement().Label != nil {
		label = statement.AsBreakStatement().Label.Text()
	}
	for node := tsx.Parent(statement); node != nil && node != owner; node = tsx.Parent(node) {
		var isTarget bool
		if label != "" {
			isTarget = node.Kind == ast.KindLabeledStatement && node.AsLabeledStatement().Label.Text() == label
		} else {
			isTarget = IsBreakTarget(node)
		}
		if isTarget {
			return false
		}
	}
	return true
}

func continuesOutside(statement *ast.Node, owner model.RepeatOwner) bool {
	label := ""
	if statement.AsContinueStatement().Label != nil {
		label = statement.AsContinueStatement().Label.Text()
	}
	if label == "" {
		return false
	}
	inside := true
	for node := tsx.Parent(statement); node != nil && !ast.IsFunctionLike(node); node = tsx.Parent(node) {
		if node == owner {
			inside = false
		}
		if node.Kind != ast.KindLabeledStatement || node.AsLabeledStatement().Label.Text() != label {
			continue
		}
		target := node.AsLabeledStatement().Statement
		for target.Kind == ast.KindLabeledStatement {
			target = target.AsLabeledStatement().Statement
		}
		return !inside && target != owner
	}
	return false
}

const (
	catchFallsThrough = 1
	catchHandlesItem  = 2
	catchExitsLoop    = 4
	catchThrows       = 8
)

// finalizer may be nil.
func withFinally(flow int, finalizer *ast.Node, owner model.RepeatOwner) int {
	if finalizer == nil {
		return flow
	}
	finalFlow := itemFailureFlow(finalizer, owner)
	handled := 0
	if finalFlow&catchFallsThrough != 0 {
		handled = flow
	}
	return (finalFlow &^ catchFallsThrough) | handled
}

func conditionalFailureFlow(statement *ast.Node, owner model.RepeatOwner) int {
	ifStatement := statement.AsIfStatement()
	condition := ast.SkipOuterExpressions(ifStatement.Expression, ast.OEKAll)
	otherwise := catchFallsThrough
	if ifStatement.ElseStatement != nil {
		otherwise = itemFailureFlow(ifStatement.ElseStatement, owner)
	}
	if condition.Kind == ast.KindFalseKeyword {
		return otherwise
	}
	branch := itemFailureFlow(ifStatement.ThenStatement, owner)
	if condition.Kind == ast.KindTrueKeyword {
		return branch
	}
	return branch | otherwise
}

func itemFailureFlow(statement *ast.Node, owner model.RepeatOwner) int {
	if statement.Kind == ast.KindBlock {
		flow := catchFallsThrough
		for _, child := range tsx.Statements(statement) {
			if flow&catchFallsThrough == 0 {
				break
			}
			flow = (flow &^ catchFallsThrough) | itemFailureFlow(child, owner)
		}
		return flow
	}
	if statement.Kind == ast.KindIfStatement {
		return conditionalFailureFlow(statement, owner)
	}
	if statement.Kind == ast.KindTryStatement {
		tryStatement := statement.AsTryStatement()
		body := itemFailureFlow(tryStatement.TryBlock, owner)
		caught := body
		if tryStatement.CatchClause != nil && body&catchThrows != 0 {
			caught = (body &^ catchThrows) | itemFailureFlow(tryStatement.CatchClause.AsCatchClause().Block, owner)
		}
		return withFinally(caught, tryStatement.FinallyBlock, owner)
	}
	if statement.Kind == ast.KindThrowStatement {
		return catchThrows
	}
	if statement.Kind == ast.KindReturnStatement {
		if ast.IsFunctionLike(owner) {
			return catchHandlesItem
		}
		return catchExitsLoop
	}
	if statement.Kind == ast.KindBreakStatement {
		if BreaksOutOf(statement, owner) {
			return catchExitsLoop
		}
		return catchFallsThrough
	}
	if statement.Kind == ast.KindContinueStatement {
		if continuesOutside(statement, owner) {
			return catchExitsLoop
		}
		return catchHandlesItem
	}
	return catchFallsThrough
}

func hasItemFailureOutcome(call *ast.Node, owner model.RepeatOwner, outcomes int) bool {
	if owner == nil {
		return false
	}
	for node := call; node != nil && node != owner; node = tsx.Parent(node) {
		statement := tsx.Parent(node)
		if statement == nil || statement.Kind != ast.KindTryStatement || statement.AsTryStatement().TryBlock != node {
			continue
		}
		tryStatement := statement.AsTryStatement()
		caught := catchThrows
		if tryStatement.CatchClause != nil {
			caught = itemFailureFlow(tryStatement.CatchClause.AsCatchClause().Block, owner)
		}
		flow := withFinally(caught, tryStatement.FinallyBlock, owner)
		if flow&outcomes != 0 {
			return true
		}
		if flow&catchThrows == 0 {
			return false
		}
	}
	return false
}

// A possible handled failure keeps item guidance, even if other paths stop the loop. owner may be nil.
func IsolatesEachItem(call *ast.Node, owner model.RepeatOwner) bool {
	return hasItemFailureOutcome(call, owner, catchFallsThrough|catchHandlesItem)
}

// Returning or breaking after catching a failure may still let an outer transaction commit.
func CatchesItemFailure(call *ast.Node, owner model.RepeatOwner) bool {
	return hasItemFailureOutcome(call, owner, catchFallsThrough|catchHandlesItem|catchExitsLoop)
}
