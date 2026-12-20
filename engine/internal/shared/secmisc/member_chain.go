// Port of lib/security/request-forgery/member-chain.ts.
package secmisc

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Property chains such as `req.query.next`, used to match a redirect guard to the request property it checks.

// memberChainResult is the TS interface `MemberChain` (renamed: the function below takes the name).
type memberChainResult struct {
	Root *ast.Node
	Path []string
}

// MemberChain: `req.query.next` or `req.query['next']`: its root and the property names read from it. Nil when
// undefined.
func MemberChain(node *ast.Node) *memberChainResult {
	value := securitybindings.StripExpression(node)
	// Collected from the outside in, so the names are reversed at the end (the TS unshifts).
	var reversedNames []string
	for value != nil && (ast.IsPropertyAccessExpression(value) || ast.IsElementAccessExpression(value)) {
		if ast.IsPropertyAccessExpression(value) {
			reversedNames = append(reversedNames, value.Name().Text())
		} else if argument := tsx.Unreparse(value.AsElementAccessExpression().ArgumentExpression); ast.IsStringLiteralLike(argument) {
			reversedNames = append(reversedNames, argument.Text())
		} else {
			return nil
		}
		value = securitybindings.StripExpression(tsx.Unreparse(value.Expression()))
	}
	if value == nil || len(reversedNames) == 0 {
		return nil
	}
	slices.Reverse(reversedNames)
	return &memberChainResult{Root: value, Path: reversedNames}
}

// SamePath: `req.query['a.b']` and `req.query.a.b` read different properties, so names are compared one by one.
func SamePath(path []string, expected []string) bool {
	return slices.Equal(path, expected)
}

// PassesChainOwner: `Object.assign(req.query, ...)` or `normalize(req)`: a call that receives the root, or an object on
// the way to the target, can overwrite the target without a visible assignment.
func PassesChainOwner(scope *ast.Node, chain memberChainResult, isRoot func(node *ast.Node) bool) bool {
	ownsTarget := func(rawArgument *ast.Node) bool {
		argument := tsx.Unreparse(rawArgument)
		if isRoot(argument) {
			return true
		}
		owner := MemberChain(argument)
		return owner != nil &&
			len(owner.Path) < len(chain.Path) &&
			SamePath(owner.Path, chain.Path[:len(owner.Path)]) &&
			isRoot(owner.Root)
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) || ast.IsNewExpression(node) {
			if slices.ContainsFunc(tsx.Arguments(node), ownsTarget) {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(scope)
}
