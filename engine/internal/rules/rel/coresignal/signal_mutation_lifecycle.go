package coresignal

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// MutationRule and ReactiveTarget are hoisted into model (ReactiveTarget is read by H-rel-core-boundary).
type MutationRule = model.MutationRule

type mutation struct {
	site, receiver *ast.Node
	// Set for a method call such as push or add, which only mutates when the value is a collection.
	method string
}

type ReactiveTarget = model.ReactiveTarget

const (
	angularMutation MutationRule = "angular-signal-mutated-in-place"
	litMutation     MutationRule = "lit-state-mutated-in-place"
	solidMutation   MutationRule = "solid-signal-mutated-in-place"
)

// Methods that run before the next render applies, so a change made there is still rendered.
func beforeRenderMethods(ruleID MutationRule, name string) bool {
	switch ruleID {
	case angularMutation:
		return name == "constructor" || name == "ngOnChanges" || name == "ngOnInit"
	case litMutation:
		return name == "constructor" || name == "willUpdate" || name == "update"
	}
	return false
}

func isSuperUpdate(node *ast.Node) bool {
	if !ast.IsCallExpression(node) {
		return false
	}
	member, ok := coresyntaxast.MemberAccess(mutationOuter(node.Expression()))
	return ok && member.Name == "update" && member.Receiver.Kind == ast.KindSuperKeyword
}

func canReachMutation(event, site, owner *ast.Node) bool {
	var exclusiveBranch, sharedLoop, crossesFinally, catchesThrow bool
	var exits *ast.Node
	for child, parent := event, tsx.Parent(event); parent != nil && child != owner; child, parent = parent, tsx.Parent(parent) {
		if ast.IsIfStatement(parent) {
			branch := parent.AsIfStatement()
			if child == branch.ThenStatement && branch.ElseStatement != nil {
				exclusiveBranch = exclusiveBranch || site.Pos() >= branch.ElseStatement.Pos() && site.End() <= branch.ElseStatement.End()
			}
		}
		if ast.IsConditionalExpression(parent) {
			branch := parent.AsConditionalExpression()
			if child == branch.WhenTrue && site.Pos() >= branch.WhenFalse.Pos() && site.End() <= branch.WhenFalse.End() {
				exclusiveBranch = true
			}
		}
		if ast.IsIterationStatement(parent, false) {
			sharedLoop = sharedLoop || site.Pos() >= parent.Pos() && site.End() <= parent.End()
		}
		if ast.IsTryStatement(parent) {
			attempt := parent.AsTryStatement()
			crossesFinally = crossesFinally || attempt.FinallyBlock != nil
			catchesThrow = catchesThrow || child == attempt.TryBlock && attempt.CatchClause != nil
		}
		if ast.IsBlock(parent) && ast.IsExpressionStatement(child) && tsx.Unreparse(child.Expression()) == event && parent.End() <= site.Pos() {
			statements := tsx.Statements(parent)
			next := slices.Index(statements, child) + 1
			exits = nil
			if next < len(statements) {
				exits = statements[next]
			}
		}
	}
	terminates := exits != nil && (ast.IsReturnStatement(exits) || ast.IsThrowStatement(exits) && !catchesThrow)
	// Different iterations can take different branches, and a finally block still runs on abrupt completion.
	return (!exclusiveBranch || sharedLoop) && (!terminates || crossesFinally)
}

// Lit renders inside super.update(), so a change made after it waits for an update nothing requests.
func followsSuperUpdate(owner *ast.Node, change mutation) bool {
	found := false
	collections.WalkSkippingFunctions(owner, func(node *ast.Node) {
		if !found && node.End() <= change.site.Pos() && isSuperUpdate(node) {
			found = canReachMutation(node, change.site, owner)
		}
	})
	return found
}

// isFreshAssignment reports `this.state = {...}` or `this.state = [...]`: a new reference always passes Lit's
// identity check, so this statement requests an update.
func isFreshAssignment(statement *ast.Node, target ReactiveTarget, typeChecker *checker.Checker) bool {
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	assignment := mutationOuter(statement.Expression())
	if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	value := mutationOuter(assignment.AsBinaryExpression().Right)
	return (ast.IsObjectLiteralExpression(value) || ast.IsArrayLiteralExpression(value)) &&
		declarationNamed(assignment.AsBinaryExpression().Left, typeChecker) == target.Declaration
}

func pausesBeforeMutation(statements []*ast.Node, boundary, owner *ast.Node) bool {
	var pauses func(*ast.Node) bool
	pauses = func(node *ast.Node) bool {
		if node.Pos() >= boundary.End() || ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsForOfStatement(node) && node.AsForInOrOfStatement().AwaitModifier != nil {
			return canReachMutation(node, boundary, owner)
		}
		// An enclosing await or yield pauses after evaluating its operand.
		if (ast.IsAwaitExpression(node) || ast.IsYieldExpression(node)) && (node.End() <= boundary.Pos() || node.Pos() >= boundary.Pos()) {
			return canReachMutation(node, boundary, owner)
		}
		return tsx.ForEachChildUntil(node, pauses)
	}
	return slices.ContainsFunc(statements, pauses)
}

// `this.state = {...source}; this.state.name = value;`: Lit applies the update that the assignment requested in a
// microtask, so changes made to the new object in the same synchronous run are rendered with it.
func completesFreshValue(site, owner *ast.Node, target ReactiveTarget, typeChecker *checker.Checker) bool {
	boundary := site
	for child, parent := site, tsx.Parent(site); parent != nil && child != owner; child, parent = parent, tsx.Parent(parent) {
		if ast.IsIterationStatement(parent, false) {
			// Later pauses in a loop can precede the mutation in its next iteration.
			boundary = parent
		}
		if !ast.IsBlock(parent) {
			continue
		}
		statements := tsx.Statements(parent)
		current := slices.Index(statements, child)
		for i := current - 1; i >= 0; i-- {
			if isFreshAssignment(statements[i], target, typeChecker) {
				return !pausesBeforeMutation(statements[i+1:current+1], boundary, owner)
			}
		}
	}
	return false
}

func isBeforeRender(owner *ast.Node, target ReactiveTarget, change mutation) bool {
	name := ""
	if ast.IsConstructorDeclaration(owner) {
		name = "constructor"
	} else if ast.IsMethodDeclaration(owner) {
		name = tsx.Text(ast.GetSourceFileOfNode(owner), owner.Name())
	}
	if name == "update" && target.RuleID == litMutation && followsSuperUpdate(owner, change) {
		return false
	}
	if beforeRenderMethods(target.RuleID, name) {
		return true
	}
	// Solid: code in the function that creates the signal runs once, before the first render reads it.
	return target.Setter != nil && coresyntaxast.EnclosingFunction(target.Declaration) == owner
}
