// Port of lib/security/taint/array-writes.ts.
// `const parts = []; for (...) parts.push(value)`: the elements a local array literal receives
// through `push` and `unshift` calls in its own function, so `parts.join(',')` carries their taint.
package taintcall

import (
	"math"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintpath"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var appendingMethods = map[string]bool{"push": true, "unshift": true}

// Methods that remove elements, which may be the appended ones.
var removingMethods = map[string]bool{"splice": true, "pop": true, "shift": true}

// Array methods that call their callback before returning, so an append inside it runs in place.
var iteratingMethods = map[string]bool{
	"forEach": true, "map": true, "flatMap": true, "filter": true, "find": true, "findIndex": true, "some": true, "every": true,
}

type arrayWrites struct {
	appends []*ast.Node
	// resets are `parts.length = 0`, `parts.splice(...)`, `parts.pop()` or `parts = ...`: writes that can drop earlier
	// appends.
	resets []*ast.Node
}

var writesByDeclarationKey = rule.NewKey[map[*ast.Node]*arrayWrites]("taintcall.writesByDeclaration")

// A nested function runs where it is written only as the callback (first argument) of an iterating
// method on an array. An async or generator callback may run its body after the call returns.
func runsInPlace(fn *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsArrowFunction(fn) && !ast.IsFunctionExpression(fn) {
		return false
	}
	if (ast.IsFunctionExpression(fn) && fn.AsFunctionExpression().AsteriskToken != nil) ||
		ast.HasSyntacticModifier(fn, ast.ModifierFlagsAsync) {
		return false
	}
	call := tsx.Parent(fn)
	if !ast.IsCallExpression(call) {
		return false
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 || tsx.Unreparse(arguments[0]) != fn {
		return false
	}
	callee := securitybindings.StripExpression(tsx.Unreparse(call.Expression()))
	if !ast.IsPropertyAccessExpression(callee) || !iteratingMethods[callee.Name().Text()] {
		return false
	}
	receiver := typeChecker.GetTypeAtLocation(callee.Expression())
	if !typeChecker.IsArrayType(receiver) && !receiver.IsTupleType() {
		return false
	}
	return !provablyEmpty(callee.Expression(), typeChecker)
}

// `[]` itself, or a `const` initialised to `[]` whose every other use is an iterating-method call
// (`source.forEach(...)`): nothing can push, write, alias or leak it, so its callbacks never run.
func provablyEmpty(receiver *ast.Node, typeChecker *checker.Checker) bool {
	node := securitybindings.StripExpression(tsx.Unreparse(receiver))
	if ast.IsArrayLiteralExpression(node) {
		return len(node.Elements()) == 0
	}
	if !ast.IsIdentifier(node) {
		return false
	}
	declaration := taintpath.DeclarationOf(node, typeChecker)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	initializer := securitybindings.StripExpression(tsx.Unreparse(declaration.Initializer()))
	if initializer == nil || !ast.IsArrayLiteralExpression(initializer) || len(initializer.Elements()) > 0 {
		return false
	}
	if declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	onlyIterated := true
	var visit func(child *ast.Node)
	visit = func(child *ast.Node) {
		if !onlyIterated {
			return
		}
		if ast.IsIdentifier(child) && child.Text() == node.Text() && child != declaration.Name() {
			if taintpath.DeclarationOf(child, typeChecker) == declaration {
				access := tsx.Parent(child)
				onlyIterated = ast.IsPropertyAccessExpression(access) &&
					tsx.Unreparse(access.Expression()) == child &&
					iteratingMethods[access.Name().Text()] &&
					ast.IsCallExpression(tsx.Parent(access)) &&
					tsx.Unreparse(tsx.Parent(access).Expression()) == access
			}
		}
		tsx.ForEachChild(child, visit)
	}
	visit(ast.GetSourceFileOfNode(declaration).AsNode())
	return onlyIterated
}

func collectWrites(declaration *ast.Node, typeChecker *checker.Checker) *arrayWrites {
	writesByDeclaration := writesByDeclarationKey.InChecker(typeChecker, func() map[*ast.Node]*arrayWrites { return map[*ast.Node]*arrayWrites{} })
	if cached := writesByDeclaration[declaration]; cached != nil {
		return cached
	}
	var appends []*ast.Node
	var resets []*ast.Node
	name := declaration.Name()
	scope := tsx.FindAncestor(declaration, func(node *ast.Node) bool { return ast.IsFunctionLike(node) || ast.IsSourceFile(node) })
	isArray := func(node *ast.Node) bool {
		return ast.IsIdentifier(name) &&
			ast.IsIdentifier(node) &&
			node.Text() == name.Text() &&
			taintpath.DeclarationOf(node, typeChecker) == declaration
	}
	if scope != nil {
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			if node != scope && ast.IsFunctionLike(node) && !runsInPlace(node, typeChecker) {
				return
			}
			if ast.IsCallExpression(node) {
				callee := securitybindings.StripExpression(tsx.Unreparse(node.Expression()))
				if ast.IsPropertyAccessExpression(callee) && isArray(tsx.Unreparse(callee.Expression())) {
					if appendingMethods[callee.Name().Text()] {
						appends = append(appends, node)
					} else if removingMethods[callee.Name().Text()] {
						resets = append(resets, node)
					}
				}
			}
			if ast.IsBinaryExpression(node) && ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
				target := securitybindings.StripExpression(tsx.Unreparse(node.AsBinaryExpression().Left))
				if isArray(target) ||
					(ast.IsPropertyAccessExpression(target) && target.Name().Text() == "length" && isArray(tsx.Unreparse(target.Expression()))) {
					resets = append(resets, node)
				}
			}
			tsx.ForEachChild(node, visit)
		}
		visit(scope)
	}
	writes := &arrayWrites{appends: appends, resets: resets}
	writesByDeclaration[declaration] = writes
	return writes
}

// AppendsBefore returns the append calls on an array-literal variable that come before use in source order and after any
// reset before it. A later append cannot reach the read except through a loop, which the
// join-after-loop shape does not need; a reset, even a conditional one, may have dropped the
// appends before it, so they are left untraced.
func AppendsBefore(declaration *ast.Node, use *ast.Node, checker *checker.Checker, initializer *ast.Node) []*ast.Node {
	writes := collectWrites(declaration, checker)
	resetEnd := 0
	for _, reset := range writes.resets {
		if reset.End() <= use.Pos() {
			resetEnd = max(resetEnd, reset.End())
		}
	}
	var reaching []*ast.Node
	for _, call := range writes.appends {
		if call.Pos() >= resetEnd && call.End() <= use.Pos() {
			reaching = append(reaching, call)
		}
	}
	if readsLiteralElement(use, initializer, reaching) {
		return nil
	}
	return reaching
}

// `parts[0]` after `const parts = ['ls']; parts.push(value)`: a `push` adds past the literal's own
// elements, so a read of one of them cannot see it. An `unshift` moves them, so it can.
func readsLiteralElement(use *ast.Node, initializer *ast.Node, appends []*ast.Node) bool {
	access := tsx.Parent(use)
	if !ast.IsElementAccessExpression(access) || tsx.Unreparse(access.Expression()) != use {
		return false
	}
	index, hasIndex := literalIndex(securitybindings.StripExpression(tsx.Unreparse(access.AsElementAccessExpression().ArgumentExpression)))
	if !hasIndex {
		return false
	}
	for _, element := range initializer.Elements() {
		if ast.IsSpreadElement(element) {
			return false
		}
	}
	for _, call := range appends {
		callee := securitybindings.StripExpression(tsx.Unreparse(call.Expression()))
		if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "push" {
			return false
		}
	}
	return index < float64(len(initializer.Elements()))
}

// `parts[0]` or `parts['0']`: a quoted index names the same element only in canonical form.
func literalIndex(index *ast.Node) (float64, bool) {
	if index == nil || !(ast.IsNumericLiteral(index) || ast.IsStringLiteral(index)) {
		return 0, false
	}
	value, ok := jskit.ToNumber(index.Text())
	if !ok || math.IsInf(value, 0) || value != math.Trunc(value) || value < 0 {
		return 0, false
	}
	if ast.IsNumericLiteral(index) || jskit.NumberToString(value) == index.Text() {
		return value, true
	}
	return 0, false
}
