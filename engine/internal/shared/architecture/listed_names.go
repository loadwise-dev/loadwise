package architecture

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// isListedName is whether an expression holds the name of an entry that a folder listing gave, such as `file` or
// `file.replace('.js', ”)` in readdirSync(folder).forEach(file => …), or the last part of a path. Such a name stays in
// the folder that it is joined to.
func isListedName(expression *ast.Node) bool {
	node := skipOuter(expression)
	for ast.IsPropertyAccessExpression(node) || ast.IsCallExpression(node) {
		if ast.IsCallExpression(node) {
			if _, name := calledName(node); name == "basename" {
				return true
			}
		}
		node = skipOuter(node.Expression())
	}
	if !ast.IsIdentifier(node) {
		return false
	}
	list := listOfElement(node)
	return list != nil && readsFolder(list, 0)
}

// listOfElement is the list that a loop variable or the parameter of a callback takes its values from. It is nil for any
// other name.
func listOfElement(identifier *ast.Node) *ast.Node {
	declares := func(name *ast.Node) bool {
		return anyNode(BindingNames(name), func(binding *ast.Node) bool { return binding.Text() == identifier.Text() })
	}
	for scope := identifier.Parent; scope != nil; scope = scope.Parent {
		switch {
		case ast.IsFunctionLike(scope):
			if anyNode(parametersOf(scope), func(parameter *ast.Node) bool { return declares(parameter.Name()) }) {
				return listOfCallback(scope)
			}
		case ast.IsForOfStatement(scope):
			loop := scope.AsForInOrOfStatement()
			if ast.IsVariableDeclarationList(loop.Initializer) && firstNamedDeclaration(loop.Initializer, declares) != nil {
				return loop.Expression
			}
		case ast.IsBlock(scope) || ast.IsSourceFile(scope):
			for _, statement := range tsx.Statements(scope) {
				if ast.IsVariableStatement(statement) && firstNamedDeclaration(statement.AsVariableStatement().DeclarationList, declares) != nil {
					return nil
				}
			}
		}
	}
	return nil
}

// listOfCallback is `list` for the callback of list.map(callback).
func listOfCallback(callback *ast.Node) *ast.Node {
	call := tsx.Parent(callback)
	if call == nil || !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(skipOuter(call.Expression())) {
		return nil
	}
	return skipOuter(call.Expression()).Expression()
}

// readsFolder is whether a list comes from readdir, possibly filtered or sorted.
func readsFolder(list *ast.Node, depth int) bool {
	node := skipOuter(list)
	for {
		switch {
		case ast.IsAwaitExpression(node):
			node = skipOuter(node.Expression())
		case ast.IsPropertyAccessExpression(node):
			node = skipOuter(node.Expression())
		case ast.IsCallExpression(node):
			switch _, name := calledName(node); name {
			case "readdir", "readdirSync":
				return true
			case "map", "flatMap":
				// The callback can put another folder before the name.
				return false
			}
			node = skipOuter(node.Expression())
		case ast.IsIdentifier(node):
			if initializer := moduleUsageConstInitializer(node); initializer != nil && depth < maximumConstantDepth {
				return readsFolder(initializer, depth+1)
			}
			return false
		default:
			return false
		}
	}
}
