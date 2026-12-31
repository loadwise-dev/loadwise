package corejsonworking

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// How many bindings and project functions a value is followed back through before its origin counts as unknown.
const maxOriginSteps = 8

// packageOrigin answers whether an untyped value was made by a dependency. An `any` alone proves nothing: an untyped
// parameter, a member of `this` in JavaScript and an unresolved project import are `any` too.
type packageOrigin struct {
	context *rule.Context
}

// isProjectAlias is a specifier that names project files: a relative path, a subpath or a tsconfig paths entry.
func (origin packageOrigin) isProjectAlias(specifier string) bool {
	if strings.HasPrefix(specifier, ".") || strings.HasPrefix(specifier, "/") || strings.HasPrefix(specifier, "#") ||
		strings.HasPrefix(specifier, "~") || strings.HasPrefix(specifier, "@/") {
		return true
	}
	if origin.context.Program == nil || origin.context.Program.TS == nil {
		return false
	}
	paths := origin.context.Program.TS.Options().Paths
	if paths == nil {
		return false
	}
	for pattern := range paths.Keys() {
		prefix, suffix, wildcard := strings.Cut(pattern, "*")
		// A bare `*` only says where to look first, so packages still match it.
		if pattern == "*" {
			continue
		}
		if specifier == pattern || (wildcard && strings.HasPrefix(specifier, prefix) && strings.HasSuffix(specifier, suffix)) {
			return true
		}
	}
	return false
}

func (origin packageOrigin) isPackage(specifier *ast.Node) bool {
	if specifier == nil || !ast.IsStringLiteralLike(specifier) || origin.isProjectAlias(specifier.Text()) {
		return false
	}
	module := origin.context.Checker.GetSymbolAtLocation(specifier)
	// A workspace package resolves to the project's own source.
	return module == nil || !slices.ContainsFunc(module.Declarations, func(declaration *ast.Node) bool {
		return ast.IsSourceFile(declaration) && !strings.Contains(declaration.AsSourceFile().FileName(), "/node_modules/")
	})
}

// comesFromPackage follows a receiver or callee back to an import or require of a package.
func (origin packageOrigin) comesFromPackage(node *ast.Node, steps int) bool {
	if node == nil || steps > maxOriginSteps {
		return false
	}
	node = unwrapped(node)
	switch {
	case ast.IsAwaitExpression(node), ast.IsPropertyAccessExpression(node), ast.IsElementAccessExpression(node),
		ast.IsNewExpression(node):
		return origin.comesFromPackage(node.Expression(), steps+1)
	case ast.IsCallExpression(node):
		callee := unwrapped(node.Expression())
		if ast.IsIdentifier(callee) && callee.Text() == "require" && len(tsx.Arguments(node)) == 1 {
			return origin.isPackage(tsx.Arguments(node)[0])
		}
		return origin.comesFromPackage(callee, steps+1) || origin.returnsFromPackage(callee, steps+1)
	case ast.IsIdentifier(node):
		symbol := origin.context.Checker.GetSymbolAtLocation(node)
		return symbol != nil && len(symbol.Declarations) > 0 && origin.declaredFromPackage(symbol.Declarations[0], steps+1)
	}
	return false
}

func (origin packageOrigin) declaredFromPackage(declaration *ast.Node, steps int) bool {
	for current := declaration; current != nil; current = tsx.Parent(current) {
		if ast.IsImportDeclaration(current) {
			return origin.isPackage(current.AsImportDeclaration().ModuleSpecifier)
		}
		if ast.IsImportEqualsDeclaration(current) {
			reference := current.AsImportEqualsDeclaration().ModuleReference
			return ast.IsExternalModuleReference(reference) && origin.isPackage(reference.Expression())
		}
		if ast.IsVariableDeclaration(current) {
			return origin.typedFromPackage(current.Type(), steps) || origin.comesFromPackage(current.Initializer(), steps)
		}
		if ast.IsParameterDeclaration(current) {
			return origin.typedFromPackage(current.Type(), steps)
		}
		// A binding pattern takes its value from the declaration around it.
		if !ast.IsBindingElement(current) && !ast.IsObjectBindingPattern(current) && !ast.IsArrayBindingPattern(current) &&
			!ast.IsImportSpecifier(current) && !ast.IsNamedImports(current) && !ast.IsImportClause(current) &&
			!ast.IsNamespaceImport(current) {
			return false
		}
	}
	return false
}

// typedFromPackage is an annotation such as `Client` or `Promise<Client>` that names a package's type.
func (origin packageOrigin) typedFromPackage(annotation *ast.Node, steps int) bool {
	if annotation == nil || steps > maxOriginSteps || !ast.IsTypeReferenceNode(annotation) {
		return false
	}
	reference := annotation.AsTypeReferenceNode()
	name := reference.TypeName
	if ast.IsIdentifier(name) && name.Text() == "Promise" && reference.TypeArguments != nil && len(reference.TypeArguments.Nodes) == 1 {
		return origin.typedFromPackage(reference.TypeArguments.Nodes[0], steps+1)
	}
	for ast.IsQualifiedName(name) {
		name = name.AsQualifiedName().Left
	}
	symbol := origin.context.Checker.GetSymbolAtLocation(name)
	return symbol != nil && len(symbol.Declarations) > 0 &&
		(ast.IsImportSpecifier(symbol.Declarations[0]) || ast.IsImportClause(symbol.Declarations[0]) ||
			ast.IsNamespaceImport(symbol.Declarations[0])) &&
		origin.declaredFromPackage(symbol.Declarations[0], steps+1)
}

// returnsFromPackage follows a project function, such as a client factory, to what it hands back.
func (origin packageOrigin) returnsFromPackage(callee *ast.Node, steps int) bool {
	if !ast.IsIdentifier(callee) || steps > maxOriginSteps {
		return false
	}
	symbol := origin.context.Checker.GetSymbolAtLocation(callee)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = origin.context.Checker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	function := symbol.ValueDeclaration
	if ast.IsVariableDeclaration(function) && function.Initializer() != nil {
		function = unwrapped(function.Initializer())
	}
	if !ast.IsFunctionLike(function) || function.Body() == nil {
		return false
	}
	if origin.typedFromPackage(function.Type(), steps+1) {
		return true
	}
	if !ast.IsBlock(function.Body()) {
		return origin.comesFromPackage(function.Body(), steps+1)
	}
	found := false
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsReturnStatement(node) {
			found = found || origin.comesFromPackage(node.Expression(), steps+1)
		} else if !found && !ast.IsFunctionLike(node) {
			node.ForEachChild(visit)
		}
		return found
	}
	function.Body().ForEachChild(visit)
	return found
}
