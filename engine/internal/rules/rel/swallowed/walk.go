package swallowed

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// walkNodes mirrors lib/reliability/walk.ts walkNodes: the root and every descendant in source order, stopping when
// the visitor returns true. The TypeScript original also replays a cached preorder for a whole source file; the order
// is the same, and this rule walks a file once.
//
// TODO(shared): lib/reliability/walk.ts is shared by every reliability rule; deduplicate with the other ports.
//
// tsx.ForEachChild would drop the subtree under a cast typescript-go synthesizes from a JSDoc `@type` tag, because the
// synthesized node is flagged Reparsed and wraps the original expression. TypeScript has no such node and visits the
// expression, so this walk looks through those casts without visiting them.
func walkNodes(root *ast.Node, visit func(node *ast.Node) bool) {
	if visit(root) {
		return
	}
	descend(root, visit)
}

// descend visits the descendants of the node; it reports whether the visitor asked to stop.
func descend(node *ast.Node, visit func(node *ast.Node) bool) bool {
	return node.ForEachChild(func(child *ast.Node) bool {
		if child.Flags&ast.NodeFlagsReparsed != 0 {
			return isReparsedCast(child) && descend(child, visit)
		}
		return visit(child) || descend(child, visit)
	})
}
