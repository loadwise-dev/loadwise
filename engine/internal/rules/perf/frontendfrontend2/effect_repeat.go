package frontendfrontend2

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// React gives these the same identity on every render, by the names that projects use for them.
var stableDependency = jsre.MustCompile(`^(?:set[A-Z]\w*|dispatch|navigate|router|history|t|i18n|\w*[rR]ef|current)$`, "")

var memoHooks = jskit.NewSet("useCallback", "useMemo")

// mayRepeat: the effect has a dependency that can change while the component stays mounted, or lists none.
func mayRepeat(effectCall *ast.Node, typeChecker *checker.Checker) bool {
	dependencies := skipOuterExpressions(astkit.RawArgument(effectCall, 1))
	if dependencies == nil || !ast.IsArrayLiteralExpression(dependencies) {
		return true
	}
	return slices.ContainsFunc(dependencies.Elements(), func(dependency *ast.Node) bool {
		return !isStableDependency(skipOuterExpressions(dependency), typeChecker)
	})
}

func isStableDependency(dependency *ast.Node, typeChecker *checker.Checker) bool {
	root, name := dependency, dependency
	if ast.IsPropertyAccessExpression(dependency) {
		name = dependency.Name()
	}
	for ast.IsPropertyAccessExpression(root) {
		root = skipOuterExpressions(root.Expression())
	}
	if ast.IsIdentifier(name) && stableDependency.Test(name.Text()) {
		return true
	}
	if !ast.IsIdentifier(root) {
		return false
	}
	symbol := sharedmisc.SymbolOf(root, typeChecker)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	return !isInsideFunction(symbol.Declarations[0]) || root == dependency && keepsIdentity(symbol.Declarations[0])
}

func isInsideFunction(node *ast.Node) bool {
	return tsx.FindAncestor(tsx.Parent(node), ast.IsFunctionLike) != nil
}

// keepsIdentity: `useRef()`, and `useCallback()` or `useMemo()` that depends on nothing.
func keepsIdentity(declaration *ast.Node) bool {
	if !ast.IsVariableDeclaration(declaration) {
		return false
	}
	call := skipOuterExpressions(declaration.Initializer())
	if call == nil || !ast.IsCallExpression(call) {
		return false
	}
	hook, _ := collections.CalleeName(call)
	dependencies := skipOuterExpressions(astkit.RawArgument(call, 1))
	return hook == "useRef" || memoHooks.Has(hook) && dependencies != nil &&
		ast.IsArrayLiteralExpression(dependencies) && len(dependencies.Elements()) == 0
}
