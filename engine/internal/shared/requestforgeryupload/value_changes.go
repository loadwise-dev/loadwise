// Port of lib/security/auth-crypto/value-changes.ts.
//
// Whether a cipher IV or option held in a variable can change before the call that uses it, shared
// by the Node `crypto` and the library cipher checks.
package requestforgeryupload

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// Whether `reference` can run before `call`: it comes earlier, sits inside the call, shares a loop
// with it, or lives in another function, which may run at any time.
func mayRunBefore(reference *ast.Node, call *ast.Node, context *model.SecurityRuleContext) bool {
	if tsx.Start(context.File, reference) < call.End() {
		return true
	}
	callFunction := coresyntaxast.EnclosingFunction(call)
	if coresyntaxast.EnclosingFunction(reference) != callFunction {
		return true
	}
	for node := tsx.Parent(call); node != nil && node != callFunction; node = tsx.Parent(node) {
		if ast.IsIterationStatement(node, false) && reference.Pos() >= node.Pos() && reference.End() <= node.End() {
			return true
		}
	}
	return false
}

// The reference hands the value on, so the value may change through that other name: a call
// argument, a member read or write, a copy to another variable, property or array, or a new value
// assigned to the variable itself.
func passesValueOn(use *ast.Node) bool {
	parent := use.Parent
	if ast.IsCallExpression(parent) {
		for _, argument := range parent.Arguments() {
			if argument == use {
				return true
			}
		}
	}
	return ((ast.IsPropertyAccessExpression(parent) || ast.IsElementAccessExpression(parent)) && parent.Expression() == use) ||
		(ast.IsVariableDeclaration(parent) && parent.Initializer() == use) ||
		(ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().Right == use) ||
		(ast.IsPropertyAssignment(parent) && parent.Initializer() == use) ||
		ast.IsShorthandPropertyAssignment(parent) ||
		ast.IsArrayLiteralExpression(parent) ||
		ast.IsAssignmentTarget(use)
}

// ReadOnlyUse reports whether a reference only reads the value; a nil ReadOnlyUse is the TS `noReadOnlyUse`.
type ReadOnlyUse func(reference *ast.Node) bool

// possibleWrites is the TS `possibleWrites` WeakMap, kept for the default `noReadOnlyUse` only: a Go function value
// has no identity to compare, and the TS cache entry is replaced whenever the predicate differs, so an uncached
// recomputation gives the same answer.
var possibleWrites = rule.NewKey[map[*ast.Node][]*ast.Node]("requestforgeryupload.possibleWrites")

// MayChangeBeforeUse: `const iv = new Uint8Array(12); crypto.getRandomValues(iv)`: a value handed on before `call` may
// change before use. `ownUse` is the reference being checked, and uses `isReadOnlyUse` accepts only
// read the value; neither counts.
func MayChangeBeforeUse(expression *ast.Node, context *model.SecurityRuleContext, ownUse *ast.Node, call *ast.Node, isReadOnlyUse ReadOnlyUse) bool {
	identifier := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if !ast.IsIdentifier(identifier) {
		return false
	}
	declaration := secexposure.VariableDeclarationOf(identifier, context.Checker)
	if declaration == nil || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	findWrites := func() []*ast.Node {
		var writes []*ast.Node
		for _, reference := range coresyntaxast.ReferencesOf(declaration.Name(), context.File.AsNode(), context.Checker) {
			if isReadOnlyUse != nil && isReadOnlyUse(reference) {
				continue
			}
			use := reference
			for ast.IsOuterExpression(use.Parent, ast.OEKAll) {
				use = use.Parent
			}
			if passesValueOn(use) {
				writes = append(writes, reference)
			}
		}
		return writes
	}
	var writes []*ast.Node
	if isReadOnlyUse == nil {
		cache := possibleWrites.InFile(context.Context, func() map[*ast.Node][]*ast.Node { return map[*ast.Node][]*ast.Node{} })
		cached, known := cache[declaration]
		if !known {
			cached = findWrites()
			cache[declaration] = cached
		}
		writes = cached
	} else {
		writes = findWrites()
	}
	for _, reference := range writes {
		if reference != ownUse && mayRunBefore(reference, call, context) {
			return true
		}
	}
	return false
}

// HasRandomFill: `Buffer.alloc(12, randomBytes(12))` uses random bytes, unlike a computed configuration value.
func HasRandomFill(value *ast.Node, context *model.SecurityRuleContext) bool {
	if !ast.IsCallExpression(value) || !ast.IsPropertyAccessExpression(tsx.Unreparse(value.Expression())) {
		return false
	}
	arguments := value.Arguments()
	if tsx.Unreparse(value.Expression()).Name().Text() != "alloc" || len(arguments) < 2 {
		return false
	}
	fill := secexposure.ResolveConstant(arguments[1], context.Checker, 0)
	if !ast.IsCallExpression(fill) {
		return false
	}
	if name, ok := secexposure.LibraryFunction(fill, context, []string{"crypto"}); ok && name == "randomBytes" {
		return true
	}
	callee := ast.SkipOuterExpressions(tsx.Unreparse(fill.Expression()), ast.OEKAll)
	return ast.IsPropertyAccessExpression(callee) &&
		callee.Name().Text() == "getRandomValues" &&
		secexposure.IsWebCryptoObject(ast.SkipOuterExpressions(tsx.Unreparse(callee.Expression()), ast.OEKAll), context.Checker)
}
