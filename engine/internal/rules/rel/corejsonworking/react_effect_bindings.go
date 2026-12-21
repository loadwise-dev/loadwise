// Port of lib/reliability/react-effect-bindings.ts.

package corejsonworking

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const maxEffectAliasDepth = 8

// Shared module binding treats a default export as a value, not a namespace. React's default
// value also exposes its hooks as members. The second result is false where the TS returns undefined.
func defaultReactMemberAlias(callee *ast.Node, typeChecker *checker.Checker) (string, bool) {
	value := callee
	seen := jskit.NewSet[*ast.Node]()
	for value != nil && ast.IsIdentifier(value) && seen.Len() < maxEffectAliasDepth {
		declaration := firstDeclaration(typeChecker.GetSymbolAtLocation(value))
		if declaration == nil || seen.Has(declaration) || !ast.IsVariableDeclaration(declaration) {
			return "", false
		}
		if !ast.IsVariableDeclarationList(declaration.Parent) {
			return "", false
		}
		if !isConstList(declaration.Parent) {
			return "", false
		}
		seen.Add(declaration)
		value = unwrapped(declaration.Initializer())
		if value == nil || !coreresource.IsAccess(value) {
			continue
		}
		binding := coresyntaxast.ResolveImportedBinding(unwrapped(expressionOf(value)), typeChecker, nil)
		if binding != nil && binding.Exported != nil && *binding.Exported == "default" && slices.Contains(collections.REACT_MODULES, binding.Module) {
			return coresyntaxast.StaticMemberName(value)
		}
		return "", false
	}
	return "", false
}

func reactEffectName(callee *ast.Node, typeChecker *checker.Checker) (string, bool) {
	var member *ast.Node
	if coreresource.IsAccess(callee) {
		member = callee
	}
	target := callee
	if member != nil {
		target = unwrapped(expressionOf(member))
	}
	binding := coresyntaxast.ResolveImportedBinding(target, typeChecker, nil)
	if binding == nil && member == nil && ast.IsIdentifier(callee) {
		binding = collections.DestructuredImportBinding(callee, typeChecker)
	}
	if binding == nil {
		return defaultReactMemberAlias(callee, typeChecker)
	}
	if !slices.Contains(collections.REACT_MODULES, binding.Module) {
		return "", false
	}
	if member != nil && binding.Exported != nil && *binding.Exported != "*" && *binding.Exported != "default" {
		return "", false
	}
	if member != nil {
		if binding.Exported == nil {
			// `binding.exported !== '*' && binding.exported !== 'default'` holds for undefined.
			return "", false
		}
		return coresyntaxast.StaticMemberName(member)
	}
	if binding.Exported == nil {
		return "", false
	}
	return *binding.Exported, true
}

func ReactEffectCall(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsCallExpression(node) {
		return nil
	}
	hook, found := reactEffectName(unwrapped(node.Expression()), typeChecker)
	if found && hook != "" && collections.REACT_EFFECTS.Has(hook) {
		return node
	}
	return nil
}

// The statement `target = value;` that writes `target`, when it runs as part of `owner` itself.
func assignmentStatementOf(target *ast.Node, owner *ast.Node) *ast.Node {
	statement := tsx.FindAncestor(target, ast.IsStatement)
	if statement == nil || !ast.IsExpressionStatement(statement) {
		return nil
	}
	assignment := unwrapped(statement.Expression())
	if assignment == nil || !ast.IsBinaryExpression(assignment) {
		return nil
	}
	if !coreresource.IsAssignmentOperator(assignment.AsBinaryExpression().OperatorToken.Kind) {
		return nil
	}
	if tsx.FindAncestor(target, ast.IsFunctionLike) != owner {
		return nil
	}
	left := tsx.Unreparse(assignment.AsBinaryExpression().Left)
	if target.Pos() >= left.Pos() && target.End() <= left.End() {
		return statement
	}
	return nil
}

// A variable initializer is evidence for the callback only while its binding remains unchanged. Returns nil for
// undefined.
func StableEffectCallback(effect *ast.Node, typeChecker *checker.Checker) *ast.Node {
	callback := unwrapped(argumentAt(effect, 0))
	if callback == nil || !ast.IsIdentifier(callback) {
		return callback
	}
	symbol := typeChecker.GetSymbolAtLocation(callback)
	declaration := firstDeclaration(symbol)
	if declaration == nil || (!ast.IsVariableDeclaration(declaration) && !ast.IsFunctionDeclaration(declaration)) {
		return callback
	}
	if ast.IsVariableDeclaration(declaration) && ast.IsVariableDeclarationList(declaration.Parent) && isConstList(declaration.Parent) {
		return callback
	}
	// A script-global variable declared elsewhere can be reassigned by any file, so its initializer proves nothing.
	if ast.IsVariableDeclaration(declaration) && ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(effect) {
		return nil
	}

	callbackName := callback.Text()
	owner := tsx.FindAncestor(declaration.Parent, ast.IsFunctionLike)
	scope := ast.GetSourceFileOfNode(declaration).AsNode()
	statementList := scope
	if owner != nil {
		scope = owner
		statementList = owner.Body()
	}
	registration := tsx.Parent(effect)
	initialStatement := declaration
	if ast.IsVariableDeclaration(declaration) {
		initialStatement = declaration.Parent.Parent
	}
	// Nested execution can reorder writes relative to registration.
	straightLineRegistration := ast.IsExpressionStatement(registration) &&
		tsx.Parent(registration) == statementList &&
		tsx.Parent(initialStatement) == statementList &&
		(ast.IsFunctionDeclaration(declaration) || initialStatement.End() <= registration.Pos())

	laterStatement := func(statement *ast.Node) bool {
		return straightLineRegistration && tsx.Parent(statement) == statementList && statement.Pos() >= registration.End()
	}

	var hasWrite func(node *ast.Node) bool
	hasWrite = func(node *ast.Node) bool {
		if ast.IsVariableDeclaration(node) && node != declaration && node.Initializer() != nil && ast.IsIdentifier(node.Name()) {
			if node.Name().Text() == callbackName && typeChecker.GetSymbolAtLocation(node.Name()) == symbol {
				return !ast.IsVariableStatement(node.Parent.Parent) || !laterStatement(node.Parent.Parent)
			}
		}
		if ast.IsIdentifier(node) && node.Text() == callbackName && ast.IsAssignmentTarget(node) {
			parent := tsx.Parent(node)
			var target *ast.Symbol
			if ast.IsShorthandPropertyAssignment(parent) && parent.Name() == node {
				target = typeChecker.GetShorthandAssignmentValueSymbol(parent)
			} else {
				target = typeChecker.GetSymbolAtLocation(node)
			}
			if target == symbol {
				statement := assignmentStatementOf(node, owner)
				return !(statement != nil && laterStatement(statement))
			}
		}
		return tsx.ForEachChildUntil(node, hasWrite)
	}

	if hasWrite(scope) {
		return nil
	}
	return callback
}
