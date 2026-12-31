package injection

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// isKeyOfFixedObject reports an identifier checked, before the query runs, to be a key of an object literal the
// project writes out: `if (!(sort in COLUMNS)) return`, `Object.keys(COLUMNS).includes(sort)`,
// `Object.hasOwn(COLUMNS, sort)` or `COLUMNS.hasOwnProperty(sort)`. `in` also accepts inherited names such as
// `constructor`, which are plain identifiers.
func isKeyOfFixedObject(identifier *ast.Node, call *ast.Node, typeChecker *checker.Checker) bool {
	key := secmisc.StableIdentifier(identifier, call, typeChecker, false)
	if key == nil {
		return false
	}
	return taintpath.IsGuardedByCondition(call, func(condition *ast.Node, truth bool) bool {
		if !truth {
			return false
		}
		object := keyCheckedObject(condition, key, typeChecker)
		return object != nil && hasFixedKeys(object, typeChecker)
	})
}

// keyCheckedObject is the object whose keys the condition compares `key` with, or nil.
func keyCheckedObject(condition *ast.Node, key *ast.Node, typeChecker *checker.Checker) *ast.Node {
	isKey := func(node *ast.Node) bool { return secmisc.SameValue(node, key, typeChecker) }
	if ast.IsBinaryExpression(condition) {
		binary := condition.AsBinaryExpression()
		if binary.OperatorToken.Kind == ast.KindInKeyword && isKey(binary.Left) {
			return tsx.Unreparse(binary.Right)
		}
		return nil
	}
	if !ast.IsCallExpression(condition) {
		return nil
	}
	arguments := tsx.Arguments(condition)
	receiver := ReceiverOf(condition)
	if receiver == nil {
		return nil
	}
	switch MethodName(condition) {
	case "includes":
		keys := skipOuterExpressions(receiver)
		if len(arguments) == 1 && isKey(arguments[0]) && isObjectCall(keys, "keys", typeChecker) && len(tsx.Arguments(keys)) == 1 {
			return tsx.Arguments(keys)[0]
		}
	case "hasOwn":
		if len(arguments) == 2 && isKey(arguments[1]) && isObjectCall(condition, "hasOwn", typeChecker) {
			return arguments[0]
		}
	case "hasOwnProperty":
		if len(arguments) == 1 && isKey(arguments[0]) {
			return receiver
		}
	}
	return nil
}

// isObjectCall is `Object.<method>(...)` on the built-in.
func isObjectCall(node *ast.Node, method string, typeChecker *checker.Checker) bool {
	return ast.IsCallExpression(node) && MethodName(node) == method &&
		coresyntaxast.IsUnshadowedGlobal(skipOuterExpressions(ReceiverOf(node)), "Object", typeChecker)
}

// hasFixedKeys: a `const` object literal, in this file or imported, whose keys are all written out and whose
// declaring file writes no property of it.
func hasFixedKeys(object *ast.Node, typeChecker *checker.Checker) bool {
	name := skipOuterExpressions(object)
	if !ast.IsIdentifier(name) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if !ast.IsVariableDeclaration(declaration) || !isConstDeclaration(declaration) || declaration.Initializer() == nil {
		return false
	}
	literal := skipOuterExpressions(declaration.Initializer())
	if !ast.IsObjectLiteralExpression(literal) || len(literal.Properties()) == 0 {
		return false
	}
	for _, property := range literal.Properties() {
		if property.Name() == nil || ast.IsComputedPropertyName(property.Name()) {
			return false
		}
	}
	return !taintpath.IsReassigned(ast.GetSourceFileOfNode(declaration).AsNode(), symbol, typeChecker, true, nil)
}
