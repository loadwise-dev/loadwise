package relmisc

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Visits every node in source order with the selected compiler, so the native engine's trees walk the same way. An
// explicit stack keeps operator chains thousands deep off the call stack. A visitor that returns `true` stops the walk.
// A nil skipChildren is the TS call without the third argument.
func WalkNodes(root *ast.Node, visit func(node *ast.Node) bool, skipChildren func(node *ast.Node) bool) {
	if visit(root) {
		return
	}
	// Give short walks room for pending siblings before append needs to grow the stack.
	const initialCapacity = 16
	pending := make([]*ast.Node, 0, initialCapacity)
	push := func(child *ast.Node) { pending = append(pending, child) }
	for node := root; ; {
		if skipChildren == nil || !skipChildren(node) {
			// Put the first child on top without allocating a slice for every node.
			firstChild := len(pending)
			tsx.ForEachChild(node, push)
			slices.Reverse(pending[firstChild:])
		}
		if len(pending) == 0 {
			return
		}
		node = pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if visit(node) {
			return
		}
	}
}
