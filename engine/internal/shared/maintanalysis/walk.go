// Port of lib/maintainability/analysis/walk.ts.
package maintanalysis

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Leave pending siblings in place and put the first new child on top.
func pushChildren(pending []*ast.Node, node *ast.Node) []*ast.Node {
	firstChild := len(pending)
	tsx.ForEachChild(node, func(child *ast.Node) { pending = append(pending, child) })
	slices.Reverse(pending[firstChild:])
	return pending
}

// WalkNodes visits every node in source order with an explicit stack.
func WalkNodes(root *ast.Node, visit func(node *ast.Node)) {
	pending := []*ast.Node{root}
	for len(pending) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		visit(node)
		pending = pushChildren(pending, node)
	}
}

// SearchNodes is like WalkNodes, for searches that prune subtrees or end at the first match. Returns whether a visit ended the walk.
func SearchNodes(root *ast.Node, visit func(node *ast.Node) model.WalkStep) bool {
	pending := []*ast.Node{root}
	for len(pending) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		step := visit(node)
		if step == model.WalkStepStop {
			return true
		}
		if step == model.WalkStepSkipChildren {
			continue
		}
		pending = pushChildren(pending, node)
	}
	return false
}
