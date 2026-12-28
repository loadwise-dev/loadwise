package taintpath

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Go-only helpers: spellings of TypeScript idioms that the typescript-go API has no direct counterpart for.

// nodeText is node.getText(): the source text of the node without leading trivia.
func nodeText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

// callArguments is call.arguments of a call or new expression, as TypeScript's tree holds it: a cast typescript-go
// synthesizes from a JSDoc `@type` around an argument is looked through. Empty for `new X` without an argument list.
func callArguments(call *ast.Node) []*ast.Node {
	arguments := tsx.Arguments(call)
	if !slices.ContainsFunc(arguments, tsx.IsReparsedCast) {
		return arguments
	}
	unwrapped := make([]*ast.Node, len(arguments))
	for position, argument := range arguments {
		unwrapped[position] = tsx.Unreparse(argument)
	}
	return unwrapped
}
