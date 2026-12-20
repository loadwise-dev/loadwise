// Port of lib/performance/orm/prisma-row-fields.ts.
//
// Which fields of a Prisma row a piece of code reads, for prisma-wide-projection. References are matched
// by symbol, so a shadowing binding or a delegate with the same name is not taken for the row.
package exposuremass

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/collectionsjson"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const argumentsName = "arguments"

// equalityOperators are EQUALITY_OPERATORS.
var equalityOperators = []ast.Kind{
	ast.KindEqualsEqualsToken,
	ast.KindEqualsEqualsEqualsToken,
	ast.KindExclamationEqualsToken,
	ast.KindExclamationEqualsEqualsToken,
}

// A shorthand `{ user }` names the property symbol; its value is the binding it references.
func referencedSymbol(use *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	parent := tsx.Parent(use)
	if ast.IsShorthandPropertyAssignment(parent) && parent.Name() == use {
		return typeChecker.GetShorthandAssignmentValueSymbol(parent)
	}
	return typeChecker.GetSymbolAtLocation(use)
}

// BindingReferences returns the references to `name` under `root` that resolve to the binding it declares; ok is
// false where the TypeScript returns undefined.
func BindingReferences(name *ast.Node, root *ast.Node, checker *checker.Checker) (references []*ast.Node, ok bool) {
	symbol := checker.GetSymbolAtLocation(name)
	if symbol == nil {
		return nil, false
	}
	references = []*ast.Node{}
	for _, use := range collectionsjson.IdentifierUses(root, name.Text(), name) {
		if referencedSymbol(use, checker) == symbol {
			references = append(references, use)
		}
	}
	return references, true
}

// `!user`, `user == null`, `if (user)` and the left side of `user && …` test whether the row exists
// without reading it.
func isPresenceCheck(use *ast.Node) bool {
	parent := tsx.Parent(use)
	if ast.IsPrefixUnaryExpression(parent) {
		return parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
	}
	if ast.IsIfStatement(parent) {
		return tsx.Unreparse(parent.Expression()) == use
	}
	if ast.IsConditionalExpression(parent) {
		return tsx.Unreparse(parent.AsConditionalExpression().Condition) == use
	}
	if !ast.IsBinaryExpression(parent) {
		return false
	}
	binary := parent.AsBinaryExpression()
	left := tsx.Unreparse(binary.Left)
	if binary.OperatorToken.Kind == ast.KindAmpersandAmpersandToken {
		return left == use
	}
	if !slices.Contains(equalityOperators, binary.OperatorToken.Kind) {
		return false
	}
	other := tsx.Unreparse(binary.Right)
	if left != use {
		other = left
	}
	return other.Kind == ast.KindNullKeyword || (ast.IsIdentifier(other) && other.Text() == "undefined")
}

// `user.name = value` replaces the field without reading the loaded value.
func isPlainWrite(access *ast.Node) bool {
	parent := tsx.Parent(access)
	if !ast.IsBinaryExpression(parent) {
		return false
	}
	binary := parent.AsBinaryExpression()
	return tsx.Unreparse(binary.Left) == access && binary.OperatorToken.Kind == ast.KindEqualsToken
}

// FollowRowReference handles one reference to a row: a field read (recorded), a field write or a presence check.
// Anything else hands the row on whole.
func FollowRowReference(use *ast.Node, fields *jskit.Set[string]) bool {
	parent := tsx.Parent(use)
	if ast.IsPropertyAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == use {
		if !isPlainWrite(parent) {
			fields.Add(parent.Name().Text())
		}
		return true
	}
	return isPresenceCheck(use)
}

// A default can run if the selected field is omitted. Nested patterns may use the field,
// and `...rest` keeps every field.
func destructuredFieldsRead(name *ast.Node, body *ast.Node, fields *jskit.Set[string], typeChecker *checker.Checker) bool {
	if !ast.IsObjectBindingPattern(name) {
		return false
	}
	for _, element := range name.Elements() {
		binding := element.AsBindingElement()
		key := binding.PropertyName
		if key == nil {
			key = element.Name()
		}
		if binding.DotDotDotToken != nil || !(ast.IsIdentifier(key) || ast.IsStringLiteral(key)) {
			return false
		}
		if binding.Initializer != nil || !ast.IsIdentifier(element.Name()) {
			fields.Add(key.Text())
			continue
		}
		references, ok := BindingReferences(element.Name(), body, typeChecker)
		if !ok {
			return false
		}
		if slices.ContainsFunc(references, func(reference *ast.Node) bool { return !isPlainWrite(reference) }) {
			fields.Add(key.Text())
		}
	}
	return true
}

// RowFieldsRead records the fields `body` reads from the row bound to `name`; false when the row is used another way.
func RowFieldsRead(name *ast.Node, body *ast.Node, fields *jskit.Set[string], checker *checker.Checker) bool {
	if !ast.IsIdentifier(name) {
		return destructuredFieldsRead(name, body, fields, checker)
	}
	references, ok := BindingReferences(name, body, checker)
	if !ok {
		return false
	}
	for _, use := range references {
		if !FollowRowReference(use, fields) {
			return false
		}
	}
	return true
}

// ReadsArguments reports whether a function body uses `arguments`. A function's `arguments` reaches the array that
// map passes as its third argument.
func ReadsArguments(body *ast.Node) bool {
	return len(collectionsjson.IdentifierUses(body, argumentsName, body)) > 0
}
