package requestnode2

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// provesUnreleasedListener requires an external emitter that can outlive the hook.
func provesUnreleasedListener(site listenerSite, typeChecker *checker.Checker) bool {
	if site.hook == nil || site.loop != nil || len(tsx.Arguments(site.call)) < 2 ||
		ast.HasSyntacticModifier(site.hook, ast.ModifierFlagsAsync) || site.hook.BodyData().AsteriskToken != nil || !ast.IsBlock(site.hook.Body()) {
		return false
	}
	effect := tsx.Parent(site.hook)
	name, imported := collections.ImportedName(effect.Expression(), typeChecker, []string{"react"})
	if !imported || (name != "useEffect" && name != "useLayoutEffect") {
		return solidWindowListener(site, effect, typeChecker)
	}
	root := receiverRoot(site.callee.Expression())
	if root == nil || declaredWithin(root, site.hook, typeChecker) {
		return false
	}
	var cleanups []*ast.Node
	var assigns, opaqueReturn bool
	var visit func(*ast.Node, bool)
	visit = func(node *ast.Node, nested bool) {
		switch {
		case ast.IsReturnStatement(node) && !nested && node.Expression() != nil:
			returned := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
			if ast.IsArrowFunction(returned) || ast.IsFunctionExpression(returned) {
				cleanups = append(cleanups, returned)
			} else {
				opaqueReturn = true
			}
		case ast.IsBinaryExpression(node) && ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind):
			assigns = true
		}
		nested = nested || ast.IsFunctionLike(node)
		tsx.ForEachChild(node, func(child *ast.Node) { visit(child, nested) })
	}
	visit(site.hook.Body(), false)
	// An assignment may record that the listener is already registered.
	if opaqueReturn || assigns {
		return false
	}
	if len(cleanups) == 0 {
		if releasesBeforeAdding(site) {
			return false
		}
		return accumulatesAcrossRuns(site, effect, root, typeChecker)
	}
	return len(cleanups) == 1 && removesOnlyOtherListeners(cleanups[0], site)
}

// A component creates a new callback per instance. If registration is its
// only use, even a separate onCleanup hook cannot remove that callback.
func solidWindowListener(site listenerSite, mount *ast.Node, typeChecker *checker.Checker) bool {
	target := site.callee.Expression()
	if site.callee.Name().Text() != "addEventListener" || !ast.IsIdentifier(target) || target.Text() != "window" ||
		len(tsx.Arguments(site.call)) != 2 || !ast.IsStringLiteralLike(tsx.Arguments(site.call)[0]) ||
		!ast.IsExpressionStatement(site.call.Parent) || site.call.Parent.Parent != site.hook.Body() ||
		!ast.IsExpressionStatement(mount.Parent) || len(tsx.Arguments(mount)) != 1 || tsx.Arguments(mount)[0] != site.hook {
		return false
	}
	name, imported := collections.ImportedName(mount.Expression(), typeChecker, []string{"solid-js"})
	body := mount.Parent.Parent
	if !imported || name != "onMount" || !collections.IsGlobalEventTarget(target, typeChecker) ||
		!ast.IsBlock(body) || !ast.IsFunctionLike(body.Parent) {
		return false
	}
	statements := tsx.Statements(body)
	last := statements[len(statements)-1]
	if !ast.IsReturnStatement(last) || last.Expression() == nil {
		return false
	}
	result := ast.SkipOuterExpressions(last.Expression(), ast.OEKAll)
	if !ast.IsJsxElement(result) && !ast.IsJsxSelfClosingElement(result) && !ast.IsJsxFragment(result) {
		return false
	}
	callback := sharedmisc.SingleUseConstValue(tsx.Arguments(site.call)[1], typeChecker, nil)
	return callback != nil && ast.IsArrowFunction(callback) && ast.IsVariableDeclaration(callback.Parent) &&
		callback.Parent.Parent.Parent.Parent == body
}

// receiverRoot is the name an emitter is reached through. A ref's element usually dies with the component,
// and `this` has its own lifetime, so neither is accepted.
func receiverRoot(receiver *ast.Node) *ast.Node {
	for {
		receiver = ast.SkipOuterExpressions(receiver, ast.OEKAll)
		if ast.IsIdentifier(receiver) {
			return receiver
		}
		if !ast.IsPropertyAccessExpression(receiver) || receiver.Name().Text() == "current" {
			return nil
		}
		receiver = receiver.Expression()
	}
}

func declaredWithin(identifier, scope *ast.Node, typeChecker *checker.Checker) bool {
	declaration := listenerValueDeclaration(identifier, typeChecker)
	return declaration != nil && tsx.FindAncestor(declaration, func(node *ast.Node) bool { return node == scope }) != nil
}

// An effect may release the previous listener itself before adding the next one.
func releasesBeforeAdding(site listenerSite) bool {
	event := literalEventName(tsx.Arguments(site.call)[0])
	return requestsql.ContainsMatchingNode(site.hook.Body(), func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) {
			return false
		}
		callee := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
		if !ast.IsPropertyAccessExpression(callee) || !isEventRemoveMethod(callee.Name().Text()) {
			return false
		}
		arguments := tsx.Arguments(node)
		if len(arguments) == 0 {
			return true
		}
		released := literalEventName(arguments[0])
		return released == "" || released == event
	}, false)
}

// The same emitter keeps a listener from every run only when something besides the emitter re-runs the effect,
// and a DOM target ignores a listener function it already has.
func accumulatesAcrossRuns(site listenerSite, effect, root *ast.Node, typeChecker *checker.Checker) bool {
	arguments := tsx.Arguments(effect)
	if len(arguments) > 1 {
		dependencies := ast.SkipOuterExpressions(arguments[1], ast.OEKAll)
		if !ast.IsArrayLiteralExpression(dependencies) || !slices.ContainsFunc(dependencies.Elements(), func(dependency *ast.Node) bool {
			dependencyRoot := dependency
			for ast.IsPropertyAccessExpression(dependencyRoot) {
				dependencyRoot = dependencyRoot.Expression()
			}
			return !ast.IsIdentifier(dependencyRoot) || dependencyRoot.Text() != root.Text()
		}) {
			return false
		}
	}
	if site.callee.Name().Text() != "addEventListener" {
		return true
	}
	listener := ast.SkipOuterExpressions(tsx.Arguments(site.call)[1], ast.OEKAll)
	if ast.IsIdentifier(listener) {
		if !declaredWithin(listener, site.hook, typeChecker) {
			return false
		}
		if ast.IsFunctionDeclaration(listenerValueDeclaration(listener, typeChecker)) {
			return true
		}
		// A local alias of an existing callback keeps the same DOM listener identity.
		listener = sharedmisc.ConstInitializer(listener, typeChecker)
	}
	return listener != nil && (ast.IsArrowFunction(listener) || ast.IsFunctionExpression(listener))
}

// removesOnlyOtherListeners accepts a cleanup made of listener removals that cannot release this registration:
// another event, a new function that was never added, or another global target.
func removesOnlyOtherListeners(cleanup *ast.Node, site listenerSite) bool {
	event := literalEventName(tsx.Arguments(site.call)[0])
	target := listenerText(site.callee.Expression())
	var removals int
	var mayRelease bool
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			removals++
			mayRelease = mayRelease || mayReleaseListener(node, event, target)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(cleanup.Body())
	return event != "" && removals > 0 && !mayRelease
}

func mayReleaseListener(removal *ast.Node, event, target string) bool {
	callee := ast.SkipOuterExpressions(removal.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) {
		return true
	}
	method := callee.Name().Text()
	arguments := tsx.Arguments(removal)
	if method == "removeAllListeners" || !isEventRemoveMethod(method) || len(arguments) < 2 {
		return true
	}
	removedEvent := literalEventName(arguments[0])
	if removedEvent == "" {
		return true
	}
	listener := ast.SkipOuterExpressions(arguments[1], ast.OEKAll)
	otherTarget := listenerText(callee.Expression())
	return removedEvent == event && !ast.IsArrowFunction(listener) && !ast.IsFunctionExpression(listener) &&
		!(isGlobalTargetName(target) && isGlobalTargetName(otherTarget) && target != otherTarget)
}

func isGlobalTargetName(name string) bool {
	return name == "window" || name == "document"
}

func literalEventName(expression *ast.Node) string {
	if literal := ast.SkipOuterExpressions(expression, ast.OEKAll); ast.IsStringLiteralLike(literal) {
		return literal.Text()
	}
	return ""
}
