// Port of lib/performance/request/commonjs-bindings.ts.
// Module bindings as older CommonJS code writes them: `var fs = require('fs')`, or a `require` of a
// package whose types are not installed.
package requestnode

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// KeepsInitialValue is keepsInitialValue: a const, or a var or let that nothing in its file assigns again, keeps the
// value it starts with. variable is a VariableDeclaration, binding a VariableDeclaration or BindingElement.
func KeepsInitialValue(variable *ast.Node, binding *ast.Node, typeChecker *checker.Checker) bool {
	if coresyntaxast.HasBitFlag(variable.Parent.Flags, ast.NodeFlagsConst) {
		return true
	}
	if !ast.IsIdentifier(binding.Name()) {
		return false
	}
	for _, reference := range coresyntaxast.ReferencesOf(binding.Name(), ast.GetSourceFileOfNode(binding).AsNode(), typeChecker) {
		if ast.IsAssignmentTarget(reference) {
			return false
		}
	}
	return true
}

// RequiredModuleOf is requiredModuleOf: the module behind `const bcrypt = require('bcrypt')` or
// `var { hashSync } = require('bcrypt')`. ok is false where TypeScript returns undefined.
func RequiredModuleOf(declaration *ast.Node, typeChecker *checker.Checker) (module string, ok bool) {
	var binding *ast.Node
	if ast.IsBindingElement(declaration) && ast.IsObjectBindingPattern(declaration.Parent) {
		binding = declaration
	}
	variable := declaration
	if binding != nil {
		variable = binding.Parent.Parent
	}
	if !ast.IsVariableDeclaration(variable) || variable.Initializer() == nil {
		return "", false
	}
	resolved := coresyntaxast.ResolveRequiredModule(sharedmisc.UnwrapExpression(variable.Initializer()), typeChecker)
	if resolved == nil {
		return "", false
	}
	target := variable
	if binding != nil {
		target = binding
	}
	if KeepsInitialValue(variable, target, typeChecker) {
		return resolved.Module, true
	}
	return "", false
}
