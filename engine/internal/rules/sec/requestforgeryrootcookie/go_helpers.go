package requestforgeryrootcookie

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Go-only helpers: the TypeScript reads these members inline (`call.arguments`, `symbol?.valueDeclaration`,
// `node.getText()`); typescript-go needs a small function for each.

// strip is `stripExpression as strip` of lib/security/request-forgery/shared.ts.
func strip(node *ast.Node) *ast.Node {
	return securitybindings.StripExpression(node)
}

// argumentAt is `call.arguments[index]`; nil where JavaScript yields undefined.
func argumentAt(call *ast.Node, index int) *ast.Node {
	arguments := astkit.Arguments(call)
	if index < 0 || index >= len(arguments) {
		return nil
	}
	return arguments[index]
}

// lastOf is `list.at(-1)`; nil for an empty list.
func lastOf(list []*ast.Node) *ast.Node {
	if len(list) == 0 {
		return nil
	}
	return list[len(list)-1]
}

// expressionOf is `node.expression` as TypeScript has it.
func expressionOf(node *ast.Node) *ast.Node {
	return tsx.Unreparse(node.Expression())
}

// exportedOf is `binding.exported ?? ”`.
func exportedOf(binding *model.ModuleBinding) string {
	if binding == nil || binding.Exported == nil {
		return ""
	}
	return *binding.Exported
}

// moduleOf is `binding?.module ?? ”`.
func moduleOf(binding *model.ModuleBinding) string {
	if binding == nil {
		return ""
	}
	return binding.Module
}

// libraryModuleIs is `library?.module === module`.
func libraryModuleIs(library *model.LibraryCall, module string) bool {
	return library != nil && library.Module != nil && *library.Module == module
}

// libraryMember is `library?.method ?? library?.exported`; ok is false when both are undefined.
func libraryMember(library *model.LibraryCall) (name string, ok bool) {
	if library == nil {
		return "", false
	}
	if library.Method != nil {
		return *library.Method, true
	}
	if library.Exported != nil {
		return *library.Exported, true
	}
	return "", false
}

// nodeText is `node.getText()`: the node's own source file supplies the text.
func nodeText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

// nodeStart is `node.getStart()`.
func nodeStart(node *ast.Node) int {
	return tsx.Start(ast.GetSourceFileOfNode(node), node)
}

// isAssignmentToken is `kind >= ts.SyntaxKind.FirstAssignment && kind <= ts.SyntaxKind.LastAssignment`.
func isAssignmentToken(kind ast.Kind) bool {
	return kind >= ast.KindFirstAssignment && kind <= ast.KindLastAssignment
}

// indexOfNode is `list.indexOf(node)`.
func indexOfNode(list []*ast.Node, node *ast.Node) int {
	for index, candidate := range list {
		if candidate == node {
			return index
		}
	}
	return -1
}
