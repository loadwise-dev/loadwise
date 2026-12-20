// Port of lib/performance/engine/reference-checks.ts.
package perfmisc

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ReferenceChecks is the object createReferenceChecks returns.
type ReferenceChecks struct {
	IsPlainReference   func(node *ast.Node) bool
	MentionsIdentifier func(node *ast.Node, name string) bool
}

// CreateReferenceChecks has no `ts` parameter: the Go engine has one syntax implementation.
func CreateReferenceChecks() ReferenceChecks {
	var isPlainReference func(node *ast.Node) bool
	isPlainReference = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) || node.Kind == ast.KindThisKeyword {
			return true
		}
		return ast.IsPropertyAccessExpression(node) && node.AsPropertyAccessExpression().QuestionDotToken == nil &&
			isPlainReference(tsx.Unreparse(node.Expression()))
	}

	mentionsIdentifier := func(node *ast.Node, name string) bool {
		found := false
		var visit func(child *ast.Node)
		visit = func(child *ast.Node) {
			if found {
				return
			}
			if ast.IsIdentifier(child) && child.Text() == name {
				found = true
			} else {
				tsx.ForEachChild(child, visit)
			}
		}
		visit(node)
		return found
	}

	return ReferenceChecks{IsPlainReference: isPlainReference, MentionsIdentifier: mentionsIdentifier}
}
