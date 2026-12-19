// Port of lib/maintainability/quality/modifiers.ts.
package maintanalysis

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// HasModifier: whether a declaration carries the modifier keyword, such as export, static or declare.
func HasModifier(node *ast.Node, kind ast.Kind) bool {
	modifiers := node.Modifiers()
	if modifiers == nil {
		return false
	}
	for _, modifier := range modifiers.Nodes {
		// typescript-go adds modifiers it synthesizes from JSDoc tags (@private, @readonly...); ts.getModifiers has none.
		if modifier.Kind == kind && !tsx.IsReparsed(modifier) {
			return true
		}
	}
	return false
}
