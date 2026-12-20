// Port of lib/performance/query-loops/query-loop-helpers.ts.
package collections

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// ReadProperty returns nil for undefined.
func ReadProperty(object *ast.Node, name string) *ast.Node {
	if object == nil || object.Kind != ast.KindObjectLiteralExpression {
		return nil
	}
	properties := object.AsObjectLiteralExpression().Properties.Nodes
	for index := len(properties) - 1; index >= 0; index-- {
		property := properties[index]
		propertyName := property.Name()
		if propertyName == nil || propertyName.Kind == ast.KindComputedPropertyName {
			return nil
		}
		if propertyName.Text() != name {
			continue
		}
		if property.Kind == ast.KindShorthandPropertyAssignment {
			return propertyName
		}
		if property.Kind == ast.KindPropertyAssignment {
			return property.Initializer()
		}
		return nil
	}
	return nil
}

func SameBinding(left *ast.Node, right *ast.Node, typeChecker *checker.Checker) bool {
	if left.Kind != ast.KindIdentifier || right.Kind != ast.KindIdentifier || left.Text() != right.Text() {
		return false
	}
	var declaration *ast.Node
	if symbol := sharedmisc.SymbolOf(left, typeChecker); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil {
		return false
	}
	rightSymbol := sharedmisc.SymbolOf(right, typeChecker)
	return rightSymbol != nil && declaration == rightSymbol.ValueDeclaration
}

func LocalInitializer(identifier *ast.Node, owner *ast.Node, typeChecker *checker.Checker) *ast.Node {
	var declaration *ast.Node
	if symbol := sharedmisc.SymbolOf(identifier, typeChecker); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration != nil &&
		declaration.Kind == ast.KindVariableDeclaration &&
		declaration.Parent.Flags&ast.NodeFlagsConst != 0 &&
		ast.GetSourceFileOfNode(declaration) == ast.GetSourceFileOfNode(owner) &&
		declaration.Pos() >= owner.Pos() &&
		declaration.End() <= owner.End() {
		return declaration.Initializer()
	}
	return nil
}

// FixedBatchSize returns ok false for undefined.
func FixedBatchSize(expression *ast.Node, typeChecker *checker.Checker) (size float64, ok bool) {
	if expression == nil {
		return 0, false
	}
	if expression.Kind == ast.KindIdentifier {
		var declaration *ast.Node
		if symbol := typeChecker.GetSymbolAtLocation(expression); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if declaration == nil || declaration.Kind != ast.KindVariableDeclaration || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
			return 0, false
		}
		expression = declaration.Initializer()
	}
	if expression != nil && expression.Kind == ast.KindNumericLiteral {
		if number, parsed := jskit.ToNumber(strings.ReplaceAll(expression.Text(), "_", "")); parsed && number > 1 {
			return number, true
		}
	}
	return 0, false
}

// The standard library's Array or ReadonlyArray, not a project type that borrows the name.
func IsArrayType(typ *checker.Type, typeChecker *checker.Checker) bool {
	symbol := typ.Symbol()
	if symbol == nil || (symbol.Name != "Array" && symbol.Name != "ReadonlyArray") {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(declaration)) {
			return true
		}
	}
	return false
}
