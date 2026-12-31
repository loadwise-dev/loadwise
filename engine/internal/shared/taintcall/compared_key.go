package taintcall

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taint"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// comparedKey is the field written by `if (field === 'slug') items[field] = value`, or nil when the key can be another.
func comparedKey(assignment *ast.Node, typeChecker *checker.Checker) *string {
	target := skipOuterExpressions(assignment.AsBinaryExpression().Left)
	if !ast.IsElementAccessExpression(target) {
		return nil
	}
	key := skipOuterExpressions(target.AsElementAccessExpression().ArgumentExpression)
	if !ast.IsIdentifier(key) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(key)
	if symbol == nil || symbol.ValueDeclaration == nil || taint.StableDeclarationKind(symbol.ValueDeclaration) != "fixed" {
		return nil
	}
	names := map[string]bool{}
	isGuarded := taintpath.IsGuardedByCondition(assignment, func(condition *ast.Node, truth bool) bool {
		if !truth || !ast.IsBinaryExpression(condition) || condition.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken {
			return false
		}
		binary := condition.AsBinaryExpression()
		compared, literal := skipOuterExpressions(binary.Left), skipOuterExpressions(binary.Right)
		if !ast.IsIdentifier(compared) || typeChecker.GetSymbolAtLocation(compared) != symbol || !ast.IsStringLiteralLike(literal) {
			return false
		}
		names[literal.Text()] = true
		return true
	})
	// `field === 'a' || field === 'b'` names two.
	if !isGuarded || len(names) != 1 {
		return nil
	}
	scope := tsx.FindAncestor(symbol.ValueDeclaration, isFunctionOrSourceFile)
	if scope == nil || taintpath.IsReassigned(scope, symbol, typeChecker, false, nil) {
		return nil
	}
	for name := range names {
		return &name
	}
	return nil
}
