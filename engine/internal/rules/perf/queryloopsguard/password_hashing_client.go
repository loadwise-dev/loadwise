package queryloopsguard

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// runsInStatefulComponent reports that an async function belongs to a component with React state. A server component
// cannot keep state, and rendering on a server does not run the component's handlers.
func runsInStatefulComponent(owner *ast.Node, typeChecker *checker.Checker) bool {
	if owner == nil || isRequestHandler(owner) || !slices.ContainsFunc(ast.GetSourceFileOfNode(owner).Imports(), func(module *ast.Node) bool {
		return module.Text() == "react"
	}) {
		return false
	}
	for component := tsx.FindAncestor(owner.Parent, ast.IsFunctionLike); component != nil; component = tsx.FindAncestor(component.Parent, ast.IsFunctionLike) {
		if body := component.Body(); body != nil && ast.IsBlock(body) && slices.ContainsFunc(tsx.Statements(body), func(statement *ast.Node) bool {
			return declaresReactState(statement, typeChecker)
		}) {
			return true
		}
	}
	return false
}

func declaresReactState(statement *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsVariableStatement(statement) {
		return false
	}
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		call := declaration.Initializer()
		if call == nil || !ast.IsCallExpression(call) {
			continue
		}
		if hook, imported := collections.ImportedName(call.Expression(), typeChecker, []string{"react"}); imported && (hook == "useState" || hook == "useReducer") {
			return true
		}
	}
	return false
}
