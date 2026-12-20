package swallowed

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// What follows adapts typescript-go's trees to the shape TypeScript gives the same JavaScript file. typescript-go
// synthesizes nodes from JSDoc (flagged Reparsed): a cast around the expression of `/** @type {T} */ (value)`, type
// annotations, modifiers. TypeScript has none of them, so a rule that reads node.parent, node.statements or an
// expression slot must look through them.

// isReparsedCast is a cast typescript-go synthesizes from a JSDoc tag.
func isReparsedCast(node *ast.Node) bool {
	if node.Flags&ast.NodeFlagsReparsed == 0 {
		return false
	}
	switch node.Kind {
	case ast.KindAsExpression, ast.KindTypeAssertionExpression, ast.KindSatisfiesExpression:
		return true
	}
	return false
}

// parentOf is node.parent as TypeScript sees it: without the synthesized casts of JavaScript files.
func parentOf(node *ast.Node) *ast.Node {
	parent := node.Parent
	for parent != nil && isReparsedCast(parent) {
		parent = parent.Parent
	}
	return parent
}

// unreparse drops the synthesized casts around an expression slot; nil stays nil.
func unreparse(node *ast.Node) *ast.Node {
	for node != nil && isReparsedCast(node) {
		node = node.Expression()
	}
	return node
}

// declaredType is node.type in TypeScript, which has no type for a JSDoc annotation.
func declaredType(node *ast.Node) *ast.Node {
	typeNode := node.Type()
	if typeNode != nil && typeNode.Flags&ast.NodeFlagsReparsed != 0 {
		return nil
	}
	return typeNode
}

func withoutReparsed(nodes []*ast.Node) []*ast.Node {
	for index, node := range nodes {
		if node.Flags&ast.NodeFlagsReparsed == 0 {
			continue
		}
		kept := append([]*ast.Node{}, nodes[:index]...)
		for _, rest := range nodes[index+1:] {
			if rest.Flags&ast.NodeFlagsReparsed == 0 {
				kept = append(kept, rest)
			}
		}
		return kept
	}
	return nodes
}

// statementsOf is block.statements or sourceFile.statements.
func statementsOf(node *ast.Node) []*ast.Node {
	return withoutReparsed(node.Statements())
}

// parametersOf is function.parameters.
func parametersOf(function *ast.Node) []*ast.Node {
	return withoutReparsed(function.Parameters())
}

// argumentsOf is call.arguments.
func argumentsOf(call *ast.Node) []*ast.Node {
	return tsx.Arguments(call)
}

// indexOf is array.indexOf(node): -1 when absent.
func indexOf(nodes []*ast.Node, node *ast.Node) int {
	for index, candidate := range nodes {
		if candidate == node {
			return index
		}
	}
	return -1
}

// elementAt is nodes[index] in JavaScript: out of range gives nil.
func elementAt(nodes []*ast.Node, index int) *ast.Node {
	if index < 0 || index >= len(nodes) {
		return nil
	}
	return nodes[index]
}

// last is nodes.at(-1).
func last(nodes []*ast.Node) *ast.Node {
	return elementAt(nodes, len(nodes)-1)
}

func isKind(node *ast.Node, kind ast.Kind) bool {
	return node != nil && node.Kind == kind
}

// isIdentifierNamed is `ts.isIdentifier(node) && node.text === name`.
func isIdentifierNamed(node *ast.Node, name string) bool {
	return node != nil && node.Kind == ast.KindIdentifier && node.Text() == name
}

// isBlockOrSourceFile is `ts.isBlock(node) || ts.isSourceFile(node)`.
func isBlockOrSourceFile(node *ast.Node) bool {
	return node != nil && (node.Kind == ast.KindBlock || node.Kind == ast.KindSourceFile)
}
