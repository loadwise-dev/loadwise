package tsx

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// ForEachChild is ts.forEachChild(node, visit) for a visitor that never stops the walk. typescript-go adds JSDoc
// nodes TypeScript does not have in JavaScript files (flagged Reparsed); they are skipped so both engines see the
// same children. A synthesized cast wraps a real expression, which is visited in the cast's place.
func ForEachChild(node *ast.Node, visit func(child *ast.Node)) {
	node.ForEachChild(func(child *ast.Node) bool {
		if IsReparsedCast(child) {
			ForEachChild(child, visit)
		} else if !IsReparsed(child) {
			visit(child)
		}
		return false
	})
}

// ForEachChildUntil is ts.forEachChild(node, visit) for a visitor whose true result stops the walk; it reports
// whether the walk was stopped.
func ForEachChildUntil(node *ast.Node, visit func(child *ast.Node) bool) bool {
	return node.ForEachChild(func(child *ast.Node) bool {
		// The synthesized cast itself is not flagged (only its cloned type is), so it is recognised before the flag
		// test; otherwise walks would visit an `as`/`satisfies` node TypeScript does not have.
		if IsReparsedCast(child) {
			return ForEachChildUntil(child, visit)
		}
		if IsReparsed(child) {
			return false
		}
		return visit(child)
	})
}

// ForEachDescendant visits the node and everything below it in source order, as a recursive ts.forEachChild does.
func ForEachDescendant(node *ast.Node, visit func(node *ast.Node)) {
	visit(node)
	var walk ast.Visitor
	walk = func(child *ast.Node) bool {
		if IsReparsedCast(child) {
			child.ForEachChild(walk)
		} else if !IsReparsed(child) {
			visit(child)
			child.ForEachChild(walk)
		}
		return false
	}
	node.ForEachChild(walk)
}

// Preorder lists the nodes below a source file in source order, the file itself first
// (lib/reliability/walk.ts walkNodes over a whole file).
func Preorder(file *ast.SourceFile) []*ast.Node {
	nodes := make([]*ast.Node, 0, 1024)
	ForEachDescendant(file.AsNode(), func(node *ast.Node) { nodes = append(nodes, node) })
	return nodes
}

// FindAncestor is ts.findAncestor(node, test): the node itself or the nearest ancestor the test accepts.
func FindAncestor(node *ast.Node, test func(node *ast.Node) bool) *ast.Node {
	for current := node; current != nil; current = Parent(current) {
		if test(current) {
			return current
		}
	}
	return nil
}

// SkipParentheses is ts.skipParentheses(node) for expressions. The casts typescript-go synthesizes around or inside
// the parentheses of `/** @type {T} */ (value)` are dropped too: TypeScript's tree has only the parentheses.
func SkipParentheses(node *ast.Node) *ast.Node {
	node = Unreparse(node)
	for node != nil && node.Kind == ast.KindParenthesizedExpression {
		node = Unreparse(node.Expression())
	}
	return node
}

// Arguments is call.arguments of a call or new expression; empty for `new X` without an argument list.
func Arguments(call *ast.Node) []*ast.Node {
	list := call.ArgumentList()
	if list == nil {
		return nil
	}
	return list.Nodes
}
