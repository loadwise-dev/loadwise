package asyncasync

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// replacedByDecorator reports a callee whose method a decorator may swap for one that returns nothing, as a store
// mutation does. NestJS decorators only record metadata; a project decorator is read for what it installs.
func replacedByDecorator(call *ast.Node, context *rule.Context) bool {
	symbol := calleeSymbol(call, context)
	if symbol == nil {
		return false
	}
	return slices.ContainsFunc(symbol.Declarations, func(declaration *ast.Node) bool {
		if !ast.IsMethodDeclaration(declaration) || declaration.Modifiers() == nil {
			return false
		}
		return slices.ContainsFunc(declaration.Modifiers().Nodes, func(modifier *ast.Node) bool {
			return ast.IsDecorator(modifier) && !keepsReturnValue(modifier.Expression(), context)
		})
	})
}

func keepsReturnValue(decorator *ast.Node, context *rule.Context) bool {
	if ast.IsCallExpression(decorator) {
		decorator = decorator.Expression()
	}
	name := decorator
	for ast.IsPropertyAccessExpression(name) {
		name = name.Expression()
	}
	if binding := coresyntaxast.ResolveImportedBinding(name, context.Checker, nil); binding != nil &&
		strings.HasPrefix(binding.Module, "@nestjs/") {
		return true
	}
	symbol := context.Checker.GetSymbolAtLocation(decorator)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = context.Checker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	definition := symbol.ValueDeclaration
	if ast.IsVariableDeclaration(definition) && definition.Initializer() != nil {
		definition = definition.Initializer()
	}
	return ast.IsFunctionLike(definition) && definition.Body() != nil && !installsSilentMethod(definition.Body())
}

// installsSilentMethod finds `descriptor.value = ...` with anything but a function that hands a result back.
func installsSilentMethod(node *ast.Node) bool {
	if ast.IsBinaryExpression(node) {
		assignment := node.AsBinaryExpression()
		if assignment.OperatorToken.Kind == ast.KindEqualsToken && ast.IsPropertyAccessExpression(assignment.Left) &&
			assignment.Left.Name().Text() == "value" && !handsResultBack(coresyntaxast.SkipParentheses(assignment.Right)) {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, installsSilentMethod)
}

func handsResultBack(function *ast.Node) bool {
	if !ast.IsArrowFunction(function) && !ast.IsFunctionExpression(function) {
		return false
	}
	return !ast.IsBlock(function.Body()) || returnsSomething(function.Body())
}

func returnsSomething(node *ast.Node) bool {
	if ast.IsReturnStatement(node) {
		return node.Expression() != nil
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
		return !ast.IsFunctionLike(child) && returnsSomething(child)
	})
}
