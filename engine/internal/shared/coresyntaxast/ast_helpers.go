// Port of lib/shared/analysis/ast-helpers.ts.
package coresyntaxast

import (
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// LoopStatement is a ForStatement, ForInStatement, ForOfStatement, WhileStatement or DoStatement node.
type LoopStatement = *ast.Node

// BitFlags is every integer type a TypeScript flag set can take in typescript-go (ast.NodeFlags, ast.SymbolFlags,
// checker.TypeFlags, ast.ModifierFlags...).
type BitFlags interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64
}

// WithoutParentheses is withoutParentheses of ast-helpers.ts.
func WithoutParentheses(expression *ast.Node) *ast.Node {
	current := expression
	for current.Kind == ast.KindParenthesizedExpression {
		current = tsx.Unreparse(current.Expression())
	}
	return current
}

// IsLoopStatement is isLoopStatement of ast-helpers.ts.
// The native compiler does not export ts.isIterationStatement.
func IsLoopStatement(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindForStatement, ast.KindForInStatement, ast.KindForOfStatement, ast.KindWhileStatement, ast.KindDoStatement:
		return true
	}
	return false
}

// IsMemberCall is a call whose callee is a property access.
func IsMemberCall(node *ast.Node) bool {
	return node.Kind == ast.KindCallExpression && tsx.Unreparse(node.Expression()).Kind == ast.KindPropertyAccessExpression
}

// IsAsyncFunction is isAsyncFunction of ast-helpers.ts.
func IsAsyncFunction(node *ast.Node) bool {
	if !ast.CanHaveModifiers(node) {
		return false
	}
	modifiers := node.Modifiers()
	if modifiers == nil {
		return false
	}
	for _, modifier := range modifiers.Nodes {
		if modifier.Kind == ast.KindAsyncKeyword {
			return true
		}
	}
	return false
}

// IsGlobalNamed: without the checker, which site fixes do not have, the name alone decides. A nil typeChecker is the
// omitted checker.
func IsGlobalNamed(identifier *ast.Node, name string, typeChecker *checker.Checker) bool {
	if typeChecker != nil {
		return IsUnshadowedGlobal(identifier, name, typeChecker)
	}
	return identifier.Text() == name
}

// IsGlobalIdentifier is an identifier that is not declared by the project: a global such as `fetch` or `Response`.
func IsGlobalIdentifier(identifier *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return true
	}
	return ast.GetSourceFileOfNode(symbol.Declarations[0]).IsDeclarationFile
}

// EnclosingFunction is the nearest function-like ancestor, crossing class boundaries; never the node itself. Nil
// where TypeScript returns undefined.
func EnclosingFunction(node *ast.Node) *ast.Node {
	return tsx.FindAncestor(tsx.Parent(node), ast.IsFunctionLike)
}

// HasBitFlag is hasBitFlag of ast-helpers.ts.
func HasBitFlag[Flags BitFlags](flags Flags, flag Flags) bool {
	masked := flags & flag
	return masked != 0
}

// HasBitMask is hasBitMask of ast-helpers.ts.
func HasBitMask[Flags BitFlags](flags Flags, mask Flags, expected Flags) bool {
	masked := flags & mask
	return masked == expected
}

// IsConstDeclaration: `await using` carries the const flag too.
func IsConstDeclaration(declaration *ast.Node) bool {
	list := declaration.Parent
	return list.Kind == ast.KindVariableDeclarationList && HasBitMask(list.Flags, ast.NodeFlagsBlockScoped, ast.NodeFlagsConst)
}

// BindingElementKey is the static key a destructuring element reads: its property name, or its position in an array
// pattern while no spread comes first. The second result is false where TypeScript returns undefined.
func BindingElementKey(step *ast.Node) (string, bool) {
	pattern := step.Parent
	if pattern.Kind == ast.KindObjectBindingPattern {
		if propertyName := step.PropertyName(); propertyName != nil {
			return StaticPropertyName(propertyName, nil)
		}
		if name := step.Name(); name.Kind == ast.KindIdentifier {
			return name.Text(), true
		}
		return "", false
	}
	if pattern.Kind != ast.KindArrayBindingPattern {
		return "", false
	}
	elements := pattern.Elements()
	position := -1
	for index, element := range elements {
		if element == step {
			position = index
			break
		}
	}
	if position < 0 {
		return "", false
	}
	for _, element := range elements[:position] {
		if element.Kind == ast.KindBindingElement && element.AsBindingElement().DotDotDotToken != nil {
			return "", false
		}
	}
	return strconv.Itoa(position), true
}

// ancestor is the node itself or its nearest ancestor that matches. It reads no syntax kinds, so it also serves trees
// parsed with bundled TypeScript.
func ancestor(node *ast.Node, predicate func(candidate *ast.Node) bool) *ast.Node {
	for current := node; current != nil; current = tsx.Parent(current) {
		if predicate(current) {
			return current
		}
	}
	return nil
}
