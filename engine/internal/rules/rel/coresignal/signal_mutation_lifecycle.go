// Port of lib/reliability/signal-mutation-lifecycle.ts.
package coresignal

import (
	"slices"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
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
	callee := mutationOuter(node.Expression())
	return ast.IsPropertyAccessExpression(callee) && tsx.Unreparse(callee.Expression()).Kind == ast.KindSuperKeyword && callee.Name().Text() == "update"
}

func superUpdateCanReach(call, site, owner *ast.Node) bool {
	var exclusiveBranch, sharedLoop, crossesFinally, catchesThrow bool
	var exits *ast.Node
	for child, parent := call, tsx.Parent(call); parent != nil && child != owner; child, parent = parent, tsx.Parent(parent) {
		if ast.IsIfStatement(parent) {
			branch := parent.AsIfStatement()
			if child == branch.ThenStatement && branch.ElseStatement != nil {
				exclusiveBranch = exclusiveBranch || site.Pos() >= branch.ElseStatement.Pos() && site.End() <= branch.ElseStatement.End()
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
		if ast.IsBlock(parent) && ast.IsExpressionStatement(child) && tsx.Unreparse(child.Expression()) == call && parent.End() <= site.Pos() {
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
			found = superUpdateCanReach(node, change.site, owner)
		}
	})
	return found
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
