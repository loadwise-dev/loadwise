// Port of lib/performance/schema/ts-helpers.ts.
package perfanalysis

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// SchemaCache: watch rebuilds can reuse a declaration while changing its imported types. The returned function maps a
// checker to its declaration table (a nil table value is a cached `undefined`).
func SchemaCache() func(typeChecker *checker.Checker) map[*ast.Node]*model.SchemaTable {
	programs := map[*checker.Checker]map[*ast.Node]*model.SchemaTable{}
	return func(typeChecker *checker.Checker) map[*ast.Node]*model.SchemaTable {
		tables, ok := programs[typeChecker]
		if !ok {
			tables = map[*ast.Node]*model.SchemaTable{}
			programs[typeChecker] = tables
		}
		return tables
	}
}

// Following `const a = b` chains further than this means the value is not a plain declaration.
const maxAliasHops = 4

const nodeModulesMarker = "/node_modules/"

// PackageOf is the package a declaration comes from under node_modules ("" and false when none).
func PackageOf(declaration *ast.Node) (name string, ok bool) {
	sourceFile := ast.GetSourceFileOfNode(declaration)
	filename := system.NormalizeSlashes(sourceFile.FileName())
	start := strings.LastIndex(filename, nodeModulesMarker)
	if start < 0 {
		return "", false
	}
	parts := strings.Split(filename[start+len(nodeModulesMarker):], "/")
	scope := parts[0]
	if strings.HasPrefix(scope, "@") {
		// `scope + '/' + name` with a missing second segment reads "undefined" in JavaScript.
		second := "undefined"
		if len(parts) > 1 {
			second = parts[1]
		}
		return scope + "/" + second, true
	}
	return scope, true
}

// ResolvedSymbol is `resolvedSymbol(node, checker)`; nil when undefined.
func ResolvedSymbol(node *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	target := node
	if ast.IsPropertyAccessExpression(node) {
		target = node.Name()
	}
	symbol := typeChecker.GetSymbolAtLocation(target)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	return symbol
}

// SymbolDeclarations is `symbolDeclarations(node, checker)`.
func SymbolDeclarations(node *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	symbol := ResolvedSymbol(node, typeChecker)
	if symbol == nil {
		return nil
	}
	return symbol.Declarations
}

// DeclaredInPackage is true when every declaration of the called name comes from one of the packages.
func DeclaredInPackage(fileSystem vfs.FS, node *ast.Node, typeChecker *checker.Checker, packages []string) bool {
	declarations := SymbolDeclarations(node, typeChecker)
	if len(declarations) == 0 {
		if !ast.IsPropertyAccessExpression(node) {
			return false
		}
		return receiverFromModel(fileSystem, node, typeChecker, packages)
	}
	for _, declaration := range declarations {
		packageName, ok := PackageOf(declaration)
		if !ok || !containsString(packages, packageName) {
			return false
		}
	}
	return true
}

// CalleeName is the called name of a call expression ("" and false when undefined).
func CalleeName(call *ast.Node) (name string, ok bool) {
	callee := call.Expression()
	if ast.IsIdentifier(callee) {
		return callee.Text(), true
	}
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text(), true
	}
	return "", false
}

// InitializerOf is the expression a name was initialized with, through `const alias = other` chains (a class
// declaration or an expression); nil when undefined.
func InitializerOf(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	current := node
	for hop := 0; hop < maxAliasHops; hop++ {
		symbol := ResolvedSymbol(current, typeChecker)
		declaration := symbolDeclaration(symbol)
		if declaration == nil {
			return nil
		}
		if ast.IsClassDeclaration(declaration) {
			return declaration
		}
		if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
			return nil
		}
		if declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
			return nil
		}
		value := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
		if !ast.IsIdentifier(value) && !ast.IsPropertyAccessExpression(value) {
			return value
		}
		current = value
	}
	return nil
}

// symbolDeclaration is `symbol?.valueDeclaration ?? symbol?.declarations?.[0]`.
func symbolDeclaration(symbol *ast.Symbol) *ast.Node {
	if symbol == nil {
		return nil
	}
	if symbol.ValueDeclaration != nil {
		return symbol.ValueDeclaration
	}
	if len(symbol.Declarations) > 0 {
		return symbol.Declarations[0]
	}
	return nil
}

// DeclaredTypeOf is the type annotation of a declaration that has one (variable, parameter, property, ...).
func DeclaredTypeOf(declaration *ast.Node) *ast.Node {
	typeNode := tsx.DeclaredType(declaration)
	if typeNode == nil || !ast.IsTypeNode(typeNode) {
		return nil
	}
	return typeNode
}

// DeclarationInitializer is the `= value` of a declaration that has one (variable, parameter, property, ...).
func DeclarationInitializer(declaration *ast.Node) *ast.Node {
	initializer := tsx.Unreparse(declarationInitializerSlot(declaration))
	if initializer == nil || !ast.IsExpression(initializer) {
		return nil
	}
	return initializer
}

// declarationInitializerSlot is `'initializer' in declaration ? declaration.initializer : undefined`.
func declarationInitializerSlot(declaration *ast.Node) *ast.Node {
	switch declaration.Kind {
	case ast.KindVariableDeclaration, ast.KindParameter, ast.KindBindingElement, ast.KindPropertyDeclaration,
		ast.KindPropertySignature, ast.KindPropertyAssignment, ast.KindEnumMember, ast.KindForStatement,
		ast.KindForInStatement, ast.KindForOfStatement, ast.KindJsxAttribute:
		return declaration.Initializer()
	}
	return nil
}

// StringValue is the text of a string literal (through outer expressions); ("", false) when undefined.
func StringValue(node *ast.Node) (value string, ok bool) {
	if node == nil {
		return "", false
	}
	skipped := ast.SkipOuterExpressions(node, ast.OEKAll)
	if skipped != nil && (ast.IsStringLiteral(skipped) || ast.IsNoSubstitutionTemplateLiteral(skipped)) {
		return skipped.Text(), true
	}
	return "", false
}

// PropertyName is the identifier, string or numeric name of a declaration; ("", false) when undefined.
func PropertyName(property *ast.Node) (name string, ok bool) {
	nameNode := declarationNameSlot(property)
	if nameNode != nil && (ast.IsIdentifier(nameNode) || ast.IsStringLiteral(nameNode) || ast.IsNumericLiteral(nameNode)) {
		return nameNode.Text(), true
	}
	return "", false
}

// declarationNameSlot is `property.name`, undefined for a node kind without one.
func declarationNameSlot(node *ast.Node) *ast.Node {
	if node == nil {
		return nil
	}
	return node.Name()
}

// ObjectProperty is the initializer of the named property of an object literal; nil when undefined.
func ObjectProperty(object *ast.Node, name string) *ast.Node {
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	for _, candidate := range object.Properties() {
		if !ast.IsPropertyAssignment(candidate) {
			continue
		}
		if candidateName, ok := PropertyName(candidate); ok && candidateName == name {
			return ast.SkipOuterExpressions(candidate.Initializer(), ast.OEKAll)
		}
	}
	return nil
}

// DecoratorsOf is `decoratorsOf(node)`.
func DecoratorsOf(node *ast.Node) []*ast.Node {
	if ast.CanHaveDecorators(node) {
		return node.Decorators()
	}
	return nil
}

// DecoratorCall reads `@Index()` or `@Index` as { name: 'Index', call, args }; nil when undefined.
func DecoratorCall(decorator *ast.Node) *model.DecoratorCall {
	expression := decorator.Expression()
	if ast.IsCallExpression(expression) && ast.IsIdentifier(expression.Expression()) {
		return &model.DecoratorCall{
			Name:   expression.Expression().Text(),
			Callee: expression.Expression(),
			Call:   expression,
			Args:   expression.Arguments(),
		}
	}
	if ast.IsIdentifier(expression) {
		return &model.DecoratorCall{Name: expression.Text(), Callee: expression, Args: []*ast.Node{}}
	}
	return nil
}

// Location is the file location of a node's start.
func Location(node *ast.Node) model.FileLocation {
	file := ast.GetSourceFileOfNode(node)
	line, character := tsx.ECMALineAndCharacter(file, tsx.Start(file, node))
	return model.FileLocation{
		SourcePosition: model.SourcePosition{Line: line + 1, Column: character + 1},
		File:           file.FileName(),
	}
}
