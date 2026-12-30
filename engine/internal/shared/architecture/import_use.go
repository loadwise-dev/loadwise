package architecture

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// keptImport is an import in TypeScript that `verbatimModuleSyntax` keeps, whether or not a name of it is read.
type keptImport struct {
	// reference is its place in the collected references.
	reference int
	bindings  []string
}

// addKeptImport also makes the walk collect how the names of the import are used.
func (collections *importCollections) addKeptImport(statement *ast.Node) {
	reference := loaderReference{literal: statement.ModuleSpecifier(), kind: model.ImportKindEager}
	// `import {} from` is written for the side effects of the module.
	if anyNode(declaredImportNames(statement), func(name *ast.Node) bool { return name != nil }) {
		bindings := importBindings(statement.ImportClause())
		for _, binding := range bindings {
			collections.candidates[binding] = true
		}
		collections.kept = append(collections.kept, keptImport{reference: len(collections.references), bindings: bindings})
	}
	collections.references = append(collections.references, reference)
}

// readAliasedNamespace records the read of `space` in `import Name = space.Name`.
func (collections *importCollections) readAliasedNamespace(statement *ast.Node) {
	if !ast.IsImportEqualsDeclaration(statement) || statement.IsTypeOnly() {
		return
	}
	name := statement.AsImportEqualsDeclaration().ModuleReference
	for ast.IsQualifiedName(name) {
		name = name.AsQualifiedName().Left
	}
	if ast.IsIdentifier(name) {
		collections.used[name.Text()] = true
	}
}

func (collections *importCollections) markTypesOnly(read func(binding string) bool) {
	for _, item := range collections.kept {
		collections.references[item.reference].typesOnly = !anyString(item.bindings, read)
	}
}

// Build scripts often mention exports in a comment, a log message or an option name.
func hasExportSyntax(source *ast.SourceFile) bool {
	if !strings.Contains(source.Text(), "export") {
		return false
	}
	for _, statement := range tsx.Statements(source.AsNode()) {
		if ast.IsExportDeclaration(statement) || ast.IsExportAssignment(statement) || tsx.HasModifier(statement, ast.KindExportKeyword) {
			return true
		}
	}
	return maintanalysis.SearchNodes(source.AsNode(), func(node *ast.Node) model.WalkStep {
		if ast.IsExportsIdentifier(node) || ast.IsModuleExportsAccessExpression(node) {
			return model.WalkStepStop
		}
		if ast.IsCallExpression(node) && ast.IsBindableObjectDefinePropertyCall(node) {
			arguments := node.Arguments()
			if ast.IsModuleIdentifier(arguments[0]) && arguments[1].Text() == "exports" {
				return model.WalkStepStop
			}
		}
		return model.WalkStepContinue
	})
}

// namesPackage tells whether a name that resolved to the importing file itself means a package, such as esbuild in
// esbuild.js. The compiler option baseUrl leads to the file, but a file without exports has no value to take from itself.
func namesPackage(sourceFile *ast.SourceFile, specifier *ast.Node) bool {
	if strings.ContainsAny(specifier.Text(), "./") || hasExportSyntax(sourceFile) {
		return false
	}
	importer := tsx.Parent(specifier)
	if ast.IsImportDeclaration(importer) {
		return importer.ImportClause() != nil
	}
	return ast.IsCallExpression(importer) && !ast.IsExpressionStatement(tsx.Parent(importer))
}
