// Package astkit reads syntax nodes the way several ported rules and fix builders do. It depends only on the parser,
// the checker and the syntax helpers below them, so any of those packages can import it.
package astkit

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Argument is call.arguments[index] with the casts typescript-go synthesizes from JSDoc looked through; nil where
// TypeScript yields undefined.
func Argument(call *ast.Node, index int) *ast.Node {
	return tsx.Unreparse(RawArgument(call, index))
}

// RawArgument is call.arguments[index] as typescript-go holds it, JSDoc casts included; nil out of range.
func RawArgument(call *ast.Node, index int) *ast.Node {
	arguments := tsx.Arguments(call)
	if index < 0 || index >= len(arguments) {
		return nil
	}
	return arguments[index]
}

// Arguments is call.arguments with the casts typescript-go synthesizes from JSDoc looked through; nil when empty.
// Treat the result as read-only: ordinary calls share the parser's argument list.
func Arguments(call *ast.Node) []*ast.Node {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	var unwrapped []*ast.Node
	for index, argument := range arguments {
		value := tsx.Unreparse(argument)
		if value == argument {
			continue
		}
		if unwrapped == nil {
			unwrapped = slices.Clone(arguments)
		}
		unwrapped[index] = value
	}
	if unwrapped != nil {
		return unwrapped
	}
	return slices.Clip(arguments)
}

// ValueDeclaration is checker.getSymbolAtLocation(node)?.valueDeclaration; an alias is not followed.
func ValueDeclaration(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil {
		return nil
	}
	return symbol.ValueDeclaration
}

// PropertyKey is the written name of a `name: value` or shorthand property; false for other members and for
// computed or numeric names.
func PropertyKey(property *ast.Node) (string, bool) {
	if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
		return "", false
	}
	name := property.Name()
	if ast.IsIdentifier(name) || ast.IsStringLiteral(name) {
		return name.Text(), true
	}
	return "", false
}

// HasExportModifier reports whether the statement carries the `export` keyword itself.
func HasExportModifier(statement *ast.Node) bool {
	return tsx.HasModifier(statement, ast.KindExportKeyword)
}

// StaticName is the name an expression spells out: a string, an identifier, the last name of a property access or
// the literal head of a template; "" otherwise and for nil.
func StaticName(expression *ast.Node) string {
	if expression == nil {
		return ""
	}
	node := callsyntax.SkipOuterExpressions(expression)
	switch {
	case ast.IsStringLiteralLike(node), ast.IsIdentifier(node):
		return node.Text()
	case ast.IsTemplateExpression(node):
		return node.AsTemplateExpression().Head.Text()
	case ast.IsPropertyAccessExpression(node):
		return node.Name().Text()
	}
	return ""
}

// StringLiteralText is the value of a string literal or plain template, looking through parentheses and assertions.
func StringLiteralText(expression *ast.Node) (string, bool) {
	if expression == nil {
		return "", false
	}
	value := callsyntax.SkipOuterExpressions(expression)
	if !ast.IsStringLiteralLike(value) {
		return "", false
	}
	return value.Text(), true
}

// FirstDeclaration is `checker.getSymbolAtLocation(node)?.declarations?.[0]`; nil when undefined.
func FirstDeclaration(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	return symbol.Declarations[0]
}

// ResolvedDeclaration is `checker.getResolvedSignature(call)?.declaration`; nil when undefined.
func ResolvedDeclaration(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	signature := typeChecker.GetResolvedSignature(call)
	if signature == nil {
		return nil
	}
	return signature.Declaration()
}
