package frontendfrontend

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// `this.onScroll = this.onScroll.bind(this)` and `this.bound = this.onScroll.bind(this)` need one step each.
const maxHandlerAliases = 3

var scrollPositionProps = jskit.NewSet("scrollTop", "scrollLeft")
var limitsCalls = jsre.MustCompile(`[tT]hrottle|[dD]ebounce|^raf|Raf|[aA]nimationFrame`, "")
var movingMethods = jskit.NewSet("scrollTo", "scrollBy", "scrollIntoView", "setProperty")

// resolveMemberHandler follows `this.onScroll` to the method, class field or component method that it names.
func resolveMemberHandler(member *ast.Node, typeChecker *checker.Checker) (*ast.Node, handlerKind) {
	target := member
	for range maxHandlerAliases {
		value := memberValue(target, typeChecker)
		if value == nil {
			return nil, handlerUnresolved
		}
		if !ast.IsCallExpression(value) {
			return functionOrUndefined(value)
		}
		target = boundFunction(value)
		if target == nil {
			return nil, kindOfHandlerCall(value)
		}
		if !ast.IsPropertyAccessExpression(target) {
			return resolveHandler(target, typeChecker)
		}
	}
	return nil, handlerUnresolved
}

// kindOfHandlerCall: only a call that says so limits how often the handler runs. Another factory may return anything.
func kindOfHandlerCall(call *ast.Node) handlerKind {
	if name, _ := collections.CalleeName(call); limitsCalls.Test(name) {
		return handlerWrapped
	}
	return handlerUnresolved
}

// boundFunction is `this.onScroll` of `this.onScroll.bind(this)`, or nil when the call is not a bind.
func boundFunction(call *ast.Node) *ast.Node {
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "bind" {
		return nil
	}
	return ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll)
}

func memberValue(member *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if symbol := perfanalysis.ResolvedSymbol(member, typeChecker); symbol != nil && symbol.ValueDeclaration != nil {
		if value := declaredValue(symbol.ValueDeclaration); value != nil {
			return value
		}
	}
	if ast.SkipOuterExpressions(member.Expression(), ast.OEKAll).Kind != ast.KindThisKeyword {
		return nil
	}
	return componentMethod(member, member.Name().Text())
}

// declaredValue is the method itself, or the value a field starts with. Nil for a field that is only declared.
func declaredValue(declaration *ast.Node) *ast.Node {
	switch {
	case ast.IsMethodDeclaration(declaration):
		return declaration
	case ast.IsPropertyDeclaration(declaration) || ast.IsPropertyAssignment(declaration):
		if declaration.Initializer() != nil {
			return ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
		}
	case ast.IsBinaryExpression(declaration):
		return ast.SkipOuterExpressions(declaration.AsBinaryExpression().Right, ast.OEKAll)
	}
	return nil
}

// componentMethod finds the name among the `methods` of the options object around the node, which is what `this` means
// in a component written with an options object.
func componentMethod(node *ast.Node, name string) *ast.Node {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if !ast.IsObjectLiteralExpression(current) {
			continue
		}
		methods := perfanalysis.ObjectProperty(current, "methods")
		if methods == nil || !ast.IsObjectLiteralExpression(methods) {
			continue
		}
		for _, property := range methods.Properties() {
			if found, named := perfanalysis.PropertyName(property); named && found == name {
				return declaredValue(property)
			}
		}
		return nil
	}
	return nil
}

// movesOrStylesElement: `bar.style.left = x`, `list.scrollTop = 0` or `list.scrollTo(...)`. Elements without a type count,
// but a component that keeps `this.scrollTop` or `state.scrollTop` writes to itself, not to the page.
func movesOrStylesElement(node *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsCallExpression(node) {
		callee := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
		return ast.IsPropertyAccessExpression(callee) && movingMethods.Has(callee.Name().Text()) && mayBelongToPage(callee, typeChecker)
	}
	if !ast.IsAssignmentExpression(node, false) {
		return false
	}
	target := ast.SkipOuterExpressions(node.AsBinaryExpression().Left, ast.OEKAll)
	if !ast.IsPropertyAccessExpression(target) {
		return false
	}
	if scrollPositionProps.Has(target.Name().Text()) {
		return mayBelongToPage(target, typeChecker)
	}
	owner := ast.SkipOuterExpressions(target.Expression(), ast.OEKAll)
	return ast.IsPropertyAccessExpression(owner) && owner.Name().Text() == "style" && mayBelongToPage(owner, typeChecker)
}

func mayBelongToPage(member *ast.Node, typeChecker *checker.Checker) bool {
	if ast.SkipOuterExpressions(member.Expression(), ast.OEKAll).Kind == ast.KindThisKeyword {
		return false
	}
	symbol := collections.DomSymbolOf(member, typeChecker)
	return symbol == nil || collections.DeclaredInDomLibrary(symbol)
}

// maxFollowedHelpers bounds the work for a handler that starts a long chain of calls.
const maxFollowedHelpers = 20

// handlerParts is the handler with the project's functions that it calls, because a handler often only calls the one that
// measures. A helper that schedules its work does it later, so it is left out.
func handlerParts(handler *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	parts := []*ast.Node{handler}
	for index := 0; index < len(parts); index++ {
		collections.WalkAll(parts[index].Body(), func(node *ast.Node) {
			if len(parts) == maxFollowedHelpers || !ast.IsCallExpression(node) {
				return
			}
			helper := calledHelper(node, typeChecker)
			if helper != nil && !slices.Contains(parts, helper) && !handlerSchedulesWork(helper, typeChecker) {
				parts = append(parts, helper)
			}
		})
	}
	return parts
}

// calledHelper is the function that `measure()` or `this.measure()` runs, or nil.
func calledHelper(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	isOwnMethod := ast.IsPropertyAccessExpression(callee) &&
		ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll).Kind == ast.KindThisKeyword
	if !isOwnMethod && !ast.IsIdentifier(callee) {
		return nil
	}
	helper, _ := resolveHandler(callee, typeChecker)
	return helper
}
