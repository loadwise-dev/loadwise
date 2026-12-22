package frontendseo

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Config and route modules are parsed on their own, without a checker to resolve the symbol.
func bindingDeclaresName(binding *ast.Node, name string) bool {
	if binding == nil {
		return false
	}
	if ast.IsIdentifier(binding) {
		return binding.Text() == name
	}
	for _, element := range binding.Elements() {
		if ast.IsBindingElement(element) && bindingDeclaresName(element.Name(), name) {
			return true
		}
	}
	return false
}

func variableStatementDeclaresName(statement *ast.Node, name string) bool {
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		if bindingDeclaresName(declaration.Name(), name) {
			return true
		}
	}
	return false
}

// Names the statements bind in their own scope, without descending into nested functions and blocks.
func blockDeclaresName(statements []*ast.Node, name string) bool {
	for _, statement := range statements {
		if ast.IsVariableStatement(statement) && variableStatementDeclaresName(statement, name) {
			return true
		}
		if (ast.IsFunctionDeclaration(statement) || ast.IsClassDeclaration(statement)) && statement.Name() != nil && statement.Name().Text() == name {
			return true
		}
	}
	return false
}

func parameterDeclaresName(function *ast.Node, name string) bool {
	for _, parameter := range tsx.Parameters(function) {
		if bindingDeclaresName(parameter.Name(), name) {
			return true
		}
	}
	return false
}

// Whether an enclosing parameter, block declaration or catch binding shadows the file-scope binding of the name.
func shadowsTopLevelName(identifier *ast.Node, sourceFile *ast.SourceFile) bool {
	name := identifier.Text()
	for current := tsx.Parent(identifier); current != nil && current != sourceFile.AsNode(); current = tsx.Parent(current) {
		if ast.IsFunctionLike(current) && parameterDeclaresName(current, name) {
			return true
		}
		if ast.IsBlock(current) && blockDeclaresName(tsx.Statements(current), name) {
			return true
		}
		if ast.IsCatchClause(current) {
			if declaration := current.AsCatchClause().VariableDeclaration; declaration != nil && bindingDeclaresName(declaration.Name(), name) {
				return true
			}
		}
	}
	return false
}
