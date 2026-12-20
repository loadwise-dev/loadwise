// Port of lib/performance/async/return-in-finally.ts.
package asyncasync

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// CheckReturnInFinally is checkReturnInFinally.
func CheckReturnInFinally(statement *ast.Node, context *rule.Context) {
	child := statement
	for parent := tsx.Parent(child); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsFunctionLike(parent) {
			return
		}
		if parent.Kind == ast.KindTryStatement && child == parent.AsTryStatement().FinallyBlock {
			context.Report(
				statement,
				"return-in-finally",
				"Returning from `finally` can replace a pending return value or suppress a thrown error. Keep cleanup in `finally` and return from `try`, `catch`, or after the `try` statement.",
				"",
				nil,
			)
			return
		}
	}
}
