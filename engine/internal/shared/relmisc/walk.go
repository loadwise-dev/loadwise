// Port of lib/reliability/walk.ts.
package relmisc

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// withSharedWalk of walk.ts keeps one traversal order only while the checks on a file run. The cached order is the
// same order walkNodes produces on its own and Go keeps no package-level state, so the replay is not needed: the
// checks run directly and every walk takes the same order.
func WithSharedWalk[Result any](sourceFile *ast.SourceFile, run func() Result) Result {
	return run()
}

// Visits every node in source order with the selected compiler, so the native engine's trees walk the same way. An
// explicit stack keeps operator chains thousands deep off the call stack. A visitor that returns `true` stops the walk.
// A nil skipChildren is the TS call without the third argument.
func WalkNodes(root *ast.Node, visit func(node *ast.Node) bool, skipChildren func(node *ast.Node) bool) {
	pending := []*ast.Node{root}
	push := func(child *ast.Node) { pending = append(pending, child) }
	for len(pending) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if visit(node) {
			return
		}
		if skipChildren != nil && skipChildren(node) {
			continue
		}
		// Put the first child on top without allocating a slice for every node.
		firstChild := len(pending)
		tsx.ForEachChild(node, push)
		slices.Reverse(pending[firstChild:])
	}
}
