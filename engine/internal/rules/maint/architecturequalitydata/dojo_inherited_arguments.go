package architecturequalitydata

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	dojoSuperclassReason = "This method calls the Dojo superclass with `this.inherited(arguments)`, which finds the overridden method through the real `arguments` object. A rest array would break the call."
	dojoDeclareModule    = "dojo/_base/declare"
)

// callsDojoSuperclass needs both the call and proof that the file uses Dojo's class system, since other code may
// have an `inherited` method of its own that takes any list.
func callsDojoSuperclass(owner *ast.Node) bool {
	source := ast.GetSourceFileOfNode(owner)
	if !strings.Contains(source.Text(), "inherited") || !strings.Contains(source.Text(), "dojo") {
		return false
	}
	return passesArgumentsToInherited(owner) && usesDojoDeclare(source.AsNode())
}

func passesArgumentsToInherited(owner *ast.Node) bool {
	return maintanalysis.SearchNodes(owner, func(node *ast.Node) model.WalkStep {
		if isMethodCallOn(node, ast.KindThisKeyword, "inherited") {
			if list := inheritedList(tsx.Arguments(node)); list != nil && isArgumentsReference(list) && argumentsOwner(list) == owner {
				return model.WalkStepStop
			}
		}
		return model.WalkStepContinue
	})
}

// inheritedList is the list whose `callee` Dojo reads: the first argument, or the one after a method name. In
// `this.inherited(method, arguments)` the function itself is handed over, so any list works there.
func inheritedList(arguments []*ast.Node) *ast.Node {
	if len(arguments) > 1 && ast.IsStringLiteralLike(arguments[0]) {
		return arguments[1]
	}
	if len(arguments) > 0 {
		return arguments[0]
	}
	return nil
}

func isMethodCallOn(node *ast.Node, receiver ast.Kind, method string) bool {
	if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(node.Expression()) {
		return false
	}
	callee := node.Expression()
	return callee.Name().Text() == method && callee.Expression().Kind == receiver
}

// usesDojoDeclare finds the module as a dependency (`define([...])`, `require`, `import`) or the older global
// `dojo.declare(...)`.
func usesDojoDeclare(file *ast.Node) bool {
	return maintanalysis.SearchNodes(file, func(node *ast.Node) model.WalkStep {
		if isDojoDeclareDependency(node) || isGlobalDojoDeclare(node) {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}

func isDojoDeclareDependency(node *ast.Node) bool {
	if !ast.IsStringLiteralLike(node) || node.Text() != dojoDeclareModule {
		return false
	}
	parent := tsx.Parent(node)
	if ast.IsArrayLiteralExpression(parent) {
		parent = tsx.Parent(parent)
	}
	if ast.IsImportDeclaration(parent) || ast.IsExternalModuleReference(parent) {
		return true
	}
	if !ast.IsCallExpression(parent) || !ast.IsIdentifier(parent.Expression()) {
		return false
	}
	loader := parent.Expression().Text()
	return loader == "define" || loader == "require"
}

func isGlobalDojoDeclare(node *ast.Node) bool {
	if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(node.Expression()) {
		return false
	}
	callee := node.Expression()
	return callee.Name().Text() == "declare" && ast.IsIdentifier(callee.Expression()) && callee.Expression().Text() == "dojo"
}
