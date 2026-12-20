// Port of lib/performance/orm/instance-save-configuration.ts.
package orminstance

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func configurationArgumentHasOwner(argument *ast.Node, typeChecker *checker.Checker, isOwner func(*ast.Node) bool) bool {
	value := sharedmisc.UnwrapExpression(argument)
	if value == nil {
		return false
	}
	if isOwner(value) {
		return true
	}
	if ast.IsObjectLiteralExpression(value) {
		for _, property := range value.Properties() {
			if member := configurationPropertyValue(property, typeChecker); member != nil && isOwner(member) {
				return true
			}
		}
	}
	return false
}

func configurationPropertyValue(owner *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if owner == nil {
		return nil
	}
	if ast.IsPropertyAssignment(owner) {
		return sharedmisc.UnwrapExpression(owner.Initializer())
	}
	if ast.IsShorthandPropertyAssignment(owner) {
		if symbol := typeChecker.GetShorthandAssignmentValueSymbol(owner); symbol != nil {
			shorthand := symbol.ValueDeclaration
			if shorthand != nil && ast.IsVariableDeclaration(shorthand) {
				parent := tsx.Parent(shorthand)
				if ast.IsVariableDeclarationList(parent) && coresyntaxast.HasBitFlag(parent.Flags, ast.NodeFlagsConst) {
					return sharedmisc.UnwrapExpression(shorthand.Initializer())
				}
			}
		}
	}
	return nil
}
