package corerules

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// isRootElementLookup covers the other ways a script reaches the html element than document.documentElement.
func isRootElementLookup(node *ast.Node) bool {
	node = tsx.SkipParentheses(node)
	switch {
	case node == nil:
		return false
	case ast.IsPropertyAccessExpression(node):
		// A script in the head fails on the body, which is not there yet, so the parent of the body proves nothing.
		parent := node.Name().Text()
		return (parent == "parentElement" || parent == "parentNode") && dottedName(node.Expression()) == "document.head"
	case ast.IsCallExpression(node):
		return isDocumentLookupOfRoot(node.AsCallExpression(), "querySelector")
	case ast.IsElementAccessExpression(node):
		access := node.AsElementAccessExpression()
		index := tsx.SkipParentheses(access.ArgumentExpression)
		list := tsx.SkipParentheses(access.Expression)
		return ast.IsNumericLiteral(index) && index.Text() == "0" && ast.IsCallExpression(list) &&
			isDocumentLookupOfRoot(list.AsCallExpression(), "getElementsByTagName")
	}
	return false
}

func isDocumentLookupOfRoot(call *ast.CallExpression, method string) bool {
	arguments := call.Arguments.Nodes
	return dottedName(call.Expression) == "document."+method && len(arguments) == 1 &&
		ast.IsStringLiteral(arguments[0]) && arguments[0].Text() == "html"
}
