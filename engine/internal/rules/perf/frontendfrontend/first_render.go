package frontendfrontend

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ConstantMemoCallback computes a value once per mount. A nested function
// returned by that callback can still run on every render.
func ConstantMemoCallback(callback *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.OutermostExpression(callback)
	call := tsx.Parent(value)
	if !reactMemoCall(call, typeChecker) {
		return false
	}
	args := tsx.Arguments(call)
	return args[0] == value && len(args[1].Elements()) == 0
}

// firstRenderReason explains that every use of a local component keeps the function of the first render, or returns "".
func firstRenderReason(declaration, outer *ast.Node, typeChecker *checker.Checker) string {
	name := declaredIdentifier(declaration)
	if name == nil {
		return ""
	}
	uses := coresyntaxast.ReferencesOf(name, outer, typeChecker)
	for _, use := range uses {
		if use != name && !insideConstantMemo(use, outer, typeChecker) {
			return ""
		}
	}
	if len(uses) == 0 {
		return ""
	}
	return "Every use of this component sits inside `useMemo` with an empty dependency list, which keeps the function from the first render, so later renders do not remount it."
}

// insideConstantMemo reports that the outer component itself computes the use's value once.
func insideConstantMemo(use, outer *ast.Node, typeChecker *checker.Checker) bool {
	for callback := enclosingFunction(use); callback != nil && callback != outer; callback = enclosingFunction(callback) {
		if ConstantMemoCallback(callback, typeChecker) && enclosingFunction(callback) == outer {
			return true
		}
	}
	return false
}
