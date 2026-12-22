// Port of lib/maintainability/quality/modifiers.ts.
package maintanalysis

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// HasModifier: whether a declaration carries the modifier keyword, such as export, static or declare.
func HasModifier(node *ast.Node, kind ast.Kind) bool {
	return tsx.HasModifier(node, kind)
}
