package requestsources

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/request"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// HasNextRouteExport checks the module boundary without assuming which
// callback implements a wrapped HTTP verb.
func HasNextRouteExport(source *ast.SourceFile) bool {
	if !nextRouteFile.Test(source.FileName()) {
		return false
	}
	return slices.ContainsFunc(tsx.Statements(source.AsNode()), exportsRouteVerb)
}

func exportsRouteVerb(statement *ast.Node) bool {
	switch {
	case ast.IsFunctionDeclaration(statement) && request.HasNamedExportModifier(statement):
		return statement.Name() != nil && httpVerbExports[statement.Name().Text()]
	case ast.IsVariableStatement(statement) && isExported(statement):
		declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList()
		return slices.ContainsFunc(declarations.Declarations.Nodes, declaresRouteVerb)
	case ast.IsExportDeclaration(statement) && !statement.IsTypeOnly():
		clause := statement.AsExportDeclaration().ExportClause
		return clause != nil && ast.IsNamedExports(clause) && slices.ContainsFunc(clause.Elements(), func(specifier *ast.Node) bool {
			return !specifier.IsTypeOnly() && httpVerbExports[specifier.Name().Text()]
		})
	}
	return false
}

func declaresRouteVerb(declaration *ast.Node) bool {
	for _, name := range coresyntaxast.BindingNames(declaration.Name(), nil).Values() {
		if httpVerbExports[name] {
			return true
		}
	}
	return false
}
