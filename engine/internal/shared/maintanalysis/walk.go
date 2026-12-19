// Port of lib/maintainability/analysis/walk.ts.
package maintanalysis

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// WalkNodes visits every node in source order with an explicit stack.
// The children buffer is local (the TS shares a module-level one), so the walk is safe on parallel goroutines.
func WalkNodes(root *ast.Node, visit func(node *ast.Node)) {
	pending := []*ast.Node{root}
	var childBuffer []*ast.Node
	for len(pending) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		visit(node)
		childBuffer = BufferChildren(childBuffer, node)
		for index := len(childBuffer) - 1; index >= 0; index-- {
			pending = append(pending, childBuffer[index])
		}
	}
}

// SearchNodes is like WalkNodes, for searches that prune subtrees or end at the first match. Returns whether a visit ended the walk.
func SearchNodes(root *ast.Node, visit func(node *ast.Node) model.WalkStep) bool {
	pending := []*ast.Node{root}
	var childBuffer []*ast.Node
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
		childBuffer = BufferChildren(childBuffer, node)
		for index := len(childBuffer) - 1; index >= 0; index-- {
			pending = append(pending, childBuffer[index])
		}
	}
	return false
}
