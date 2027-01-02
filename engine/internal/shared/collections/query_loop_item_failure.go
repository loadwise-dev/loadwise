package collections

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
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

// itemFailures reads how a failure of one item leaves the owner's body; typeChecker may be nil.
type itemFailures struct {
	owner       model.RepeatOwner
	typeChecker *checker.Checker
}

// finalizer may be nil.
func (failures itemFailures) withFinally(flow int, finalizer *ast.Node) int {
	if finalizer == nil {
		return flow
	}
	finalFlow := failures.flow(finalizer)
	handled := 0
	if finalFlow&catchFallsThrough != 0 {
		handled = flow
	}
	return (finalFlow &^ catchFallsThrough) | handled
}

func (failures itemFailures) conditionalFlow(statement *ast.Node) int {
	ifStatement := statement.AsIfStatement()
	condition := ast.SkipOuterExpressions(ifStatement.Expression, ast.OEKAll)
	otherwise := catchFallsThrough
	if ifStatement.ElseStatement != nil {
		otherwise = failures.flow(ifStatement.ElseStatement)
	}
	if condition.Kind == ast.KindFalseKeyword {
		return otherwise
	}
	branch := failures.flow(ifStatement.ThenStatement)
	if condition.Kind == ast.KindTrueKeyword {
		return branch
	}
	return branch | otherwise
}

func (failures itemFailures) flow(statement *ast.Node) int {
	if statement.Kind == ast.KindBlock {
		flow := catchFallsThrough
		for _, child := range tsx.Statements(statement) {
			if flow&catchFallsThrough == 0 {
				break
			}
			flow = (flow &^ catchFallsThrough) | failures.flow(child)
		}
		return flow
	}
	if statement.Kind == ast.KindIfStatement {
		return failures.conditionalFlow(statement)
	}
	if statement.Kind == ast.KindTryStatement {
		tryStatement := statement.AsTryStatement()
		body := failures.flow(tryStatement.TryBlock)
		caught := body
		if tryStatement.CatchClause != nil && body&catchThrows != 0 {
			caught = (body &^ catchThrows) | failures.flow(tryStatement.CatchClause.AsCatchClause().Block)
		}
		return failures.withFinally(caught, tryStatement.FinallyBlock)
	}
	if statement.Kind == ast.KindThrowStatement {
		return catchThrows
	}
	if statement.Kind == ast.KindReturnStatement {
		if ast.IsFunctionLike(failures.owner) {
			return catchHandlesItem
		}
		return catchExitsLoop
	}
	if statement.Kind == ast.KindBreakStatement {
		if BreaksOutOf(statement, failures.owner) {
			return catchExitsLoop
		}
		return catchFallsThrough
	}
	if statement.Kind == ast.KindContinueStatement {
		if continuesOutside(statement, failures.owner) {
			return catchExitsLoop
		}
		return catchHandlesItem
	}
	if statement.Kind == ast.KindExpressionStatement && failures.alwaysThrows(ast.SkipOuterExpressions(statement.Expression(), ast.OEKAll)) {
		return catchThrows
	}
	return catchFallsThrough
}

// alwaysThrows: `rethrow(error)` ends the item like a throw statement when the function cannot return.
func (failures itemFailures) alwaysThrows(expression *ast.Node) bool {
	call := expression
	if ast.IsAwaitExpression(expression) {
		call = ast.SkipOuterExpressions(expression.Expression(), ast.OEKAll)
	}
	if failures.typeChecker == nil || !ast.IsCallExpression(call) {
		return false
	}
	if failures.typeChecker.GetTypeAtLocation(expression).Flags()&checker.TypeFlagsNever != 0 {
		return true
	}
	called := calledBody(call, failures.typeChecker)
	if called == nil || ast.GetCombinedModifierFlags(called)&ast.ModifierFlagsAsync != 0 && call == expression {
		return false
	}
	// The flow does not look into loops and switches, where the function can still return.
	return itemFailureFlow(called.Body(), called) == catchThrows && !returnsAnywhere(called.Body())
}

func returnsAnywhere(body *ast.Node) bool {
	returns := false
	WalkSkippingFunctions(body, func(node *ast.Node) { returns = returns || ast.IsReturnStatement(node) })
	return returns
}

// calledBody is the plain function with a block that a call by name runs, or nil.
func calledBody(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if !ast.IsIdentifier(callee) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(callee)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	called := symbol.ValueDeclaration
	if ast.IsVariableDeclaration(called) && called.Parent.Flags&ast.NodeFlagsConst != 0 && called.Initializer() != nil {
		called = ast.SkipOuterExpressions(called.Initializer(), ast.OEKAll)
	}
	if !coresyntaxast.IsFunctionWithBody(called) || !ast.IsBlock(called.Body()) || ast.GetFunctionFlags(called)&ast.FunctionFlagsGenerator != 0 {
		return nil
	}
	return called
}

// itemFailureFlow reads the statement alone, without following the functions it calls.
func itemFailureFlow(statement *ast.Node, owner model.RepeatOwner) int {
	return itemFailures{owner: owner}.flow(statement)
}

// BranchEndsLoop requires an immediate exit on both arms. A surrounding
// catch or finally could turn a throw or return into a retry.
func BranchEndsLoop(statement, owner *ast.Node) bool {
	if !ast.IsIfStatement(statement) || !coresyntaxast.IsLoopStatement(owner) {
		return false
	}
	branch := statement.AsIfStatement()
	if branch.ElseStatement == nil {
		return false
	}
	thenExit, elseExit := directExitArm(branch.ThenStatement), directExitArm(branch.ElseStatement)
	if thenExit == nil || elseExit == nil {
		return false
	}
	for child := statement; child.Parent != owner; child = child.Parent {
		parent := child.Parent
		if parent == nil {
			return false
		}
		switch parent.Kind {
		case ast.KindBlock, ast.KindIfStatement, ast.KindCatchClause:
		case ast.KindTryStatement:
			attempt := parent.AsTryStatement()
			if child != attempt.FinallyBlock && (child != attempt.CatchClause || attempt.FinallyBlock != nil) {
				return false
			}
		default:
			return false
		}
	}
	// A break only stops the inner traversal. Two returns also end an
	// enclosing loop unless a catch or finally can redirect control.
	bothReturn := ast.IsReturnStatement(thenExit) && ast.IsReturnStatement(elseExit)
	for parent := owner.Parent; parent != nil && !ast.IsFunctionLike(parent); parent = parent.Parent {
		if ast.IsTryStatement(parent) {
			bothReturn = false
		}
		if coresyntaxast.IsLoopStatement(parent) && !bothReturn {
			return false
		}
	}
	// Each arm is a direct return, throw or break. The ancestor walk above
	// excludes switches, labels and inner loops that could absorb a break.
	return true
}

func directExitArm(statement *ast.Node) *ast.Node {
	if ast.IsBlock(statement) {
		steps := tsx.Statements(statement)
		if len(steps) != 1 {
			return nil
		}
		statement = steps[0]
	}
	if ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement) || ast.IsBreakStatement(statement) {
		return statement
	}
	return nil
}

func hasItemFailureOutcome(call *ast.Node, owner model.RepeatOwner, typeChecker *checker.Checker, outcomes int) bool {
	if owner == nil {
		return false
	}
	failures := itemFailures{owner: owner, typeChecker: typeChecker}
	for node := call; node != nil && node != owner; node = tsx.Parent(node) {
		statement := tsx.Parent(node)
		if statement == nil || statement.Kind != ast.KindTryStatement || statement.AsTryStatement().TryBlock != node {
			continue
		}
		tryStatement := statement.AsTryStatement()
		caught := catchThrows
		if tryStatement.CatchClause != nil {
			caught = failures.flow(tryStatement.CatchClause.AsCatchClause().Block)
		}
		flow := failures.withFinally(caught, tryStatement.FinallyBlock)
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
func IsolatesEachItem(call *ast.Node, owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	return hasItemFailureOutcome(call, owner, typeChecker, catchFallsThrough|catchHandlesItem)
}

// Returning or breaking after catching a failure may still let an outer transaction commit.
func CatchesItemFailure(call *ast.Node, owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	return hasItemFailureOutcome(call, owner, typeChecker, catchFallsThrough|catchHandlesItem|catchExitsLoop)
}
