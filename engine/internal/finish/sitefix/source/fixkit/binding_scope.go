package fixkit

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// BindingConflict checks where a new reference will resolve. A global has no
// expected scope. For a reused import the module binding itself is allowed.
func BindingConflict(site *ast.Node, name string, expectedScope *ast.Node) bool {
	source := ast.GetSourceFileOfNode(site)
	if !strings.Contains(source.Text(), name) && !strings.Contains(source.Text(), `\u`) {
		return false
	}
	var conflicts func(*ast.Node) bool
	conflicts = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && node.Text() == name {
			parent := tsx.Parent(node)
			if architecture.IntroducesBinding(node) || ast.IsEnumDeclaration(parent) || ast.IsModuleDeclaration(parent) {
				scope := architecture.BindingScope(node)
				return scope == nil || scope != expectedScope && scope.Pos() <= site.Pos() && site.End() <= scope.End()
			}
		}
		return tsx.ForEachChildUntil(node, conflicts)
	}
	return conflicts(source.AsNode())
}
