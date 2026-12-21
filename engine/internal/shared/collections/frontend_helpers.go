// Port of lib/performance/frontend/frontend-helpers.ts.
// Constants and helpers shared by the frontend performance rule modules: where a name comes from
// (its import, or the lib.dom declaration behind it) and the AST walks the rules use.
package collections

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Never mutated after initialisation.
var REACT_MODULES = []string{"react", "preact", "preact/hooks", "preact/compat"}
var VUE_MODULES = []string{"vue", "@vue/runtime-core"}
var ANGULAR_MODULES = []string{"@angular/core"}

// Nuxt re-exports Vue's API from its virtual modules, and declares the auto-imported names as globals typed
// `typeof import('vue')['onMounted']` in its generated declarations.
var nuxtVueModules = append(slices.Clone(VUE_MODULES), "#imports", "#app")
var nuxtAutoImportsFile = jsre.MustCompile(`[\\/]\.nuxt[\\/](?:types[\\/])?imports\.d\.ts$`, "")
var nuxtVueGlobalType = jsre.MustCompile(`^typeof\s+import\(\s*['"](?:vue|@vue\/runtime-core)['"]\s*\)\s*\[\s*['"]([\w$]+)['"]\s*\]$`, "")

var REACT_EFFECTS = jskit.NewSet("useEffect", "useLayoutEffect")
var domLibFile = jsre.MustCompile(`[\\/]lib\.(?:dom|webworker)(?:\.[a-z]+)*\.d\.ts$`, "")

// EffectCallbackResult is `{ hook, body }`.
type EffectCallbackResult struct {
	Hook string
	// Body is the Block node of the effect callback.
	Body *ast.Node
}

func CalleeName(call *ast.Node) (name string, ok bool) {
	expression := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if expression.Kind == ast.KindIdentifier {
		return expression.Text(), true
	}
	if expression.Kind == ast.KindPropertyAccessExpression {
		return expression.Name().Text(), true
	}
	return "", false
}

// DestructuredImportBinding resolves `useState` in `const { useState } = React`, where `React` is a whole-module
// import binding. It returns nil for any other declaration.
func DestructuredImportBinding(identifier *ast.Node, typeChecker *checker.Checker) *model.ModuleBinding {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	element := symbol.Declarations[0]
	if !ast.IsBindingElement(element) || element.AsBindingElement().DotDotDotToken != nil || element.Initializer() != nil {
		return nil
	}
	pattern := tsx.Parent(element)
	if !ast.IsObjectBindingPattern(pattern) {
		return nil
	}
	variable := tsx.Parent(pattern)
	if !ast.IsVariableDeclaration(variable) || variable.Initializer() == nil {
		return nil
	}
	if tsx.Parent(variable).Flags&ast.NodeFlagsBlockScoped != ast.NodeFlagsConst {
		return nil
	}
	owner := securitybindings.ImportedFrom(ast.SkipOuterExpressions(variable.Initializer(), ast.OEKAll), typeChecker)
	if owner == nil || owner.Exported == nil || (*owner.Exported != "*" && *owner.Exported != "default") {
		return nil
	}
	member := element.PropertyName()
	if member == nil {
		member = element.Name()
	}
	if !ast.IsIdentifier(member) && !ast.IsStringLiteral(member) {
		return nil
	}
	exported := member.Text()
	return &model.ModuleBinding{Module: owner.Module, Exported: &exported}
}

// The export name `expression` refers to when it is imported from one of `modules`: `useEffect`,
// `React.useEffect`, `const { useEffect } = React`. ok is false for undefined.
func ImportedName(expression *ast.Node, typeChecker *checker.Checker, modules []string) (name string, ok bool) {
	target := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if target.Kind == ast.KindIdentifier {
		binding := securitybindings.ImportedFrom(target, typeChecker)
		if binding == nil {
			binding = DestructuredImportBinding(target, typeChecker)
		}
		if binding != nil && slices.Contains(modules, binding.Module) && binding.Exported != nil {
			return *binding.Exported, true
		}
		return "", false
	}
	if target.Kind != ast.KindPropertyAccessExpression {
		return "", false
	}
	binding := securitybindings.ImportedFrom(target.Expression(), typeChecker)
	isWholeModule := binding != nil && binding.Exported != nil && (*binding.Exported == "*" || *binding.Exported == "default")
	if isWholeModule && slices.Contains(modules, binding.Module) {
		return target.Name().Text(), true
	}
	return "", false
}

func DeclaredInDomLibrary(symbol *ast.Symbol) bool {
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if domLibFile.Test(ast.GetSourceFileOfNode(declaration).FileName()) {
			return true
		}
	}
	return false
}

func DomSymbolOf(node *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	if node.Kind == ast.KindPropertyAccessExpression {
		return typeChecker.GetSymbolAtLocation(node.Name())
	}
	return typeChecker.GetSymbolAtLocation(node)
}

// hasName is `'name' in node && Boolean(node.name)`: a node kind without a name member reports none.
func hasName(node *ast.Node) bool {
	return node.Name() != nil
}

func OwnerNameOf(symbol *ast.Symbol) (name string, ok bool) {
	if symbol == nil || len(symbol.Declarations) == 0 {
		return "", false
	}
	owner := symbol.Declarations[0].Parent
	if owner == nil || !hasName(owner) {
		return "", false
	}
	if owner.Name().Kind == ast.KindIdentifier {
		return owner.Name().Text(), true
	}
	return "", false
}

// `setInterval`, `window.setInterval`, `new WebSocket(...)`: the callee is the browser's own
// declaration.
func IsBrowserGlobal(callee *ast.Node, typeChecker *checker.Checker) bool {
	return DeclaredInDomLibrary(DomSymbolOf(ast.SkipOuterExpressions(callee, ast.OEKAll), typeChecker))
}

// `window`, `document`, `document.body`: targets that outlive any component.
func IsGlobalEventTarget(expression *ast.Node, typeChecker *checker.Checker) bool {
	current := ast.SkipOuterExpressions(expression, ast.OEKAll)
	for current.Kind == ast.KindPropertyAccessExpression {
		current = ast.SkipOuterExpressions(current.Expression(), ast.OEKAll)
	}
	return current.Kind == ast.KindIdentifier && DeclaredInDomLibrary(typeChecker.GetSymbolAtLocation(current))
}

func IsArrayValue(expression *ast.Node, typeChecker *checker.Checker) bool {
	typ := typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(expression))
	symbol := typ.Symbol()
	if symbol == nil {
		return false
	}
	return symbol.Name == "Array" || symbol.Name == "ReadonlyArray"
}

func WalkSkippingFunctions(root *ast.Node, visit func(node *ast.Node)) {
	var walk func(node *ast.Node)
	walk = func(node *ast.Node) {
		if node != root && ast.IsFunctionLike(node) {
			return
		}
		visit(node)
		tsx.ForEachChild(node, walk)
	}
	walk(root)
}

func WalkAll(root *ast.Node, visit func(node *ast.Node)) {
	var walk func(node *ast.Node)
	walk = func(node *ast.Node) {
		visit(node)
		tsx.ForEachChild(node, walk)
	}
	walk(root)
}

// EffectCallback returns nil when the call is not a React effect with a block-bodied callback.
func EffectCallback(call *ast.Node, typeChecker *checker.Checker) *EffectCallbackResult {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	callback := ast.SkipOuterExpressions(arguments[0], ast.OEKAll)
	isFunction := callback.Kind == ast.KindArrowFunction || callback.Kind == ast.KindFunctionExpression
	if !isFunction || callback.Body().Kind != ast.KindBlock {
		return nil
	}
	hook, ok := ImportedName(call.Expression(), typeChecker, REACT_MODULES)
	if !ok || !REACT_EFFECTS.Has(hook) {
		return nil
	}
	return &EffectCallbackResult{Hook: hook, Body: callback.Body()}
}

// An unimported name resolves to the global Nuxt generated for it.
func isNuxtAutoImport(expression *ast.Node, typeChecker *checker.Checker, exportName string) bool {
	target := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if target.Kind != ast.KindIdentifier {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(target)
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if declaration.Kind != ast.KindVariableDeclaration {
			continue
		}
		typeNode := tsx.DeclaredType(declaration)
		if typeNode == nil {
			continue
		}
		file := ast.GetSourceFileOfNode(declaration)
		if !nuxtAutoImportsFile.Test(file.FileName()) {
			continue
		}
		match := nuxtVueGlobalType.Exec(tsx.Text(file, typeNode))
		if match == nil {
			continue
		}
		if captured, found := match.Group(1); found && captured == exportName {
			return true
		}
	}
	return false
}

func IsVueImport(expression *ast.Node, typeChecker *checker.Checker, exportName string) bool {
	if name, ok := ImportedName(expression, typeChecker, nuxtVueModules); ok && name == exportName {
		return true
	}
	return isNuxtAutoImport(expression, typeChecker, exportName)
}
