// Loop analysis for the route action walk: iteration guards and the do-loop analysis that keeps a
// condition guard only on the paths that actually reach the condition.
package securitybindingsexpress

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// walkBranch is one branch of the walk.
type walkBranch struct {
	exits     bool
	checked   bool
	callbacks map[*ast.Node]ActionFunction
}

// loopWalk is the execution state the loop analysis reads and updates on the surrounding walk.
type loopWalk interface {
	visit(node *ast.Node) bool
	branch(node *ast.Node) walkBranch
	intersectCallbacks(callbacks map[*ast.Node]ActionFunction)
	authSeen() bool
	setAuthSeen(value bool)
}

// routeActionLoops analyzes the loops of a route action.
type routeActionLoops struct {
	// A synchronous Boolean predicate can return false while the request continues, so its result
	// only counts as a guard where the caller proves the rejection.
	ignoreBooleanAuthCalls bool
	continueWithoutAuth    bool
	activeDoLoops          []*doLoopContext
	// labeledContinues holds the labels a `continue label` reached without authorization. A nested loop
	// restores continueWithoutAuth on the way out, so the labeled loop reads these.
	labeledContinues map[*ast.Node]bool
	walk             loopWalk
}

func newRouteActionLoops(walk loopWalk) *routeActionLoops {
	return &routeActionLoops{walk: walk, labeledContinues: map[*ast.Node]bool{}}
}

func (loops *routeActionLoops) withIgnoredBooleanAuth(ignore bool, run func()) {
	previous := loops.ignoreBooleanAuthCalls
	loops.ignoreBooleanAuthCalls = ignore
	defer func() { loops.ignoreBooleanAuthCalls = previous }()
	run()
}

func (loops *routeActionLoops) noteJump(jump *ast.Node) {
	authSeen := loops.walk.authSeen()
	if ast.IsContinueStatement(jump) && !authSeen {
		loops.continueWithoutAuth = true
		if target := resolveJumpTarget(jump); target != nil && ast.IsLabeledStatement(target) {
			loops.labeledContinues[target] = true
		}
	}
	recordDoLoopJump(jump, loops.activeDoLoops, authSeen)
}

// continuedWithoutAuthByLabel reports whether a nested loop continued this one before authorization.
func (loops *routeActionLoops) continuedWithoutAuthByLabel(loop *ast.Node) bool {
	for label := loop.Parent; label != nil && ast.IsLabeledStatement(label); label = label.Parent {
		if loops.labeledContinues[label] {
			return true
		}
	}
	return false
}

func (loops *routeActionLoops) visitLoop(node *ast.Node) bool {
	previousContinue := loops.continueWithoutAuth
	loops.continueWithoutAuth = false
	defer func() { loops.continueWithoutAuth = previousContinue }()
	if ast.IsForStatement(node) {
		forStatement := node.AsForStatement()
		if forStatement.Initializer != nil {
			loops.walk.visit(forStatement.Initializer)
		}
		if forStatement.Condition != nil {
			loops.walk.visit(forStatement.Condition)
		}
		beforeBody := loops.walk.authSeen()
		body := loops.walk.branch(forStatement.Statement)
		loops.walk.intersectCallbacks(body.callbacks)
		skippedAuth := loops.continueWithoutAuth || loops.continuedWithoutAuthByLabel(node)
		incrementorGuarded := !skippedAuth && (body.exits || body.checked)
		if forStatement.Incrementor != nil {
			if incrementorGuarded {
				loops.walk.setAuthSeen(true)
			}
			loops.walk.intersectCallbacks(loops.walk.branch(forStatement.Incrementor).callbacks)
			loops.walk.setAuthSeen(beforeBody)
		}
		return true
	}
	if ast.IsWhileStatement(node) {
		loops.walk.visit(node.Expression())
		loops.walk.intersectCallbacks(loops.walk.branch(node.Statement()).callbacks)
		return true
	}
	if ast.IsForInStatement(node) || ast.IsForOfStatement(node) {
		loops.walk.visit(node.Expression())
		loops.walk.intersectCallbacks(loops.walk.branch(node.Initializer()).callbacks)
		loops.walk.intersectCallbacks(loops.walk.branch(node.Statement()).callbacks)
		return true
	}
	if ast.IsDoStatement(node) {
		loops.visitDoStatement(node)
		return true
	}
	return false
}

func (loops *routeActionLoops) visitDoStatement(node *ast.Node) {
	beforeBody := loops.walk.authSeen()
	context := &doLoopContext{
		node:                node,
		ownLabels:           collectOwnLabels(node),
		continuedToLoop:     false,
		continueWithoutAuth: false,
		exitsLoop:           false,
		exitsWithoutAuth:    false,
	}
	loops.activeDoLoops = append(loops.activeDoLoops, context)
	bodyExits := false
	func() {
		defer func() { loops.activeDoLoops = loops.activeDoLoops[:len(loops.activeDoLoops)-1] }()
		bodyExits = loops.walk.visit(node.Statement())
	}()
	reachesCondition := !bodyExits || context.continuedToLoop
	if reachesCondition {
		if bodyExits {
			loops.walk.setAuthSeen(!context.continueWithoutAuth)
		} else {
			loops.walk.setAuthSeen(loops.walk.authSeen() && !context.continueWithoutAuth)
		}
		loops.withIgnoredBooleanAuth(true, func() { loops.walk.visit(node.Expression()) })
	}
	if context.exitsLoop {
		if context.exitsWithoutAuth {
			loops.walk.setAuthSeen(beforeBody)
		} else if !reachesCondition {
			loops.walk.setAuthSeen(true)
		}
	}
}
