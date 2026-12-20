package injectionmysql

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Go-only helpers shared by the files of this package.

// skipOuterExpressions is ts.skipOuterExpressions(node) with its default kinds; nil stays nil.
func skipOuterExpressions(node *ast.Node) *ast.Node {
	if node == nil {
		return nil
	}
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// argumentAt is `call.arguments[index]`, nil where the TypeScript reads undefined.
func argumentAt(call *ast.Node, index int) *ast.Node {
	arguments := tsx.Arguments(call)
	if index < 0 || index >= len(arguments) {
		return nil
	}
	return tsx.Unreparse(arguments[index])
}

// unreparsedArguments is `call.arguments` with the casts typescript-go synthesizes from JSDoc looked through.
func unreparsedArguments(call *ast.Node) []*ast.Node {
	arguments := tsx.Arguments(call)
	result := make([]*ast.Node, len(arguments))
	for index, argument := range arguments {
		result[index] = tsx.Unreparse(argument)
	}
	return result
}

// stringSet builds a read-only membership set.
func stringSet(members ...string) map[string]bool {
	set := make(map[string]bool, len(members))
	for _, member := range members {
		set[member] = true
	}
	return set
}

// libraryModule is `library?.module`, with ok false for undefined.
func libraryModule(library *model.LibraryCall) (module string, ok bool) {
	if library == nil || library.Module == nil {
		return "", false
	}
	return *library.Module, true
}

// startOf is `node.getStart()`: a byte offset in the node's own file.
func startOf(node *ast.Node) int {
	return tsx.Start(ast.GetSourceFileOfNode(node), node)
}

// programOf is `context.program`: the compiler program, nil where the TypeScript has none.
func programOf(context *model.SecurityRuleContext) *compiler.Program {
	if context.Program == nil {
		return nil
	}
	return context.Program.TS
}
