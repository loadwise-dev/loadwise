// Port of lib/reliability/required-member.ts.
package coreboundary

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// `const has = require('lodash').has` binds one export of the required module. Nil where the TS returns undefined.
func requiredMemberBinding(identifier *ast.Node, typeChecker *checker.Checker) *model.ModuleBinding {
	declaration := firstDeclaration(typeChecker.GetSymbolAtLocation(identifier))
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return nil
	}
	member := skipOuterExpressions(declaration.Initializer())
	if !ast.IsPropertyAccessExpression(member) {
		return nil
	}
	required := skipOuterExpressions(expressionOf(member))
	if !ast.IsCallExpression(required) || !ast.IsIdentifier(expressionOf(required)) {
		return nil
	}
	arguments := tsx.Arguments(required)
	if expressionOf(required).Text() != "require" || len(arguments) != 1 {
		return nil
	}
	moduleArgument := arguments[0]
	if !ast.IsStringLiteralLike(moduleArgument) {
		return nil
	}
	exported := member.Name().Text()
	return &model.ModuleBinding{Module: moduleArgument.Text(), Exported: &exported}
}
