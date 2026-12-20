// Port of lib/maintainability/quality/console-tooling.ts.
package architecture

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var buildHooks = map[string]bool{"buildStart": true, "buildEnd": true, "generateBundle": true, "writeBundle": true, "closeBundle": true}

var exportsWord = jsre.MustCompile(`\bexports\b`, "")

func vitePluginTypes(source *ast.SourceFile) map[string]bool {
	types := map[string]bool{}
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(statement) ||
			!ast.IsStringLiteral(statement.ModuleSpecifier()) ||
			statement.ModuleSpecifier().Text() != "vite" {
			continue
		}
		clause := statement.ImportClause()
		if clause == nil {
			continue
		}
		imports := clause.AsImportClause().NamedBindings
		if imports == nil || !ast.IsNamedImports(imports) {
			continue
		}
		for _, specifier := range imports.Elements() {
			if specifier.PropertyNameOrName().Text() == "Plugin" {
				types[specifier.Name().Text()] = true
			}
		}
	}
	return types
}

func returnedBuildHook(owner *ast.Node, types map[string]bool) bool {
	if owner == nil || !ast.IsMethodDeclaration(owner) || !ast.IsIdentifier(owner.Name()) || !buildHooks[owner.Name().Text()] {
		return false
	}
	object := owner.Parent
	if !ast.IsObjectLiteralExpression(object) ||
		!ast.IsReturnStatement(tsx.Parent(object)) ||
		!ast.IsBlock(tsx.Parent(object).Parent) {
		return false
	}
	factory := tsx.Parent(object).Parent.Parent
	if !ast.IsFunctionDeclaration(factory) || !ast.IsSourceFile(factory.Parent) {
		return false
	}
	factoryType := tsx.DeclaredType(factory)
	if factoryType == nil ||
		!ast.IsTypeReferenceNode(factoryType) ||
		!ast.IsIdentifier(factoryType.AsTypeReferenceNode().TypeName) ||
		!types[factoryType.AsTypeReferenceNode().TypeName.Text()] ||
		len(factory.TypeParameters()) > 0 {
		return false
	}
	buildOnly := false
	for _, property := range object.Properties() {
		if ast.IsSpreadAssignment(property) || ast.IsComputedPropertyName(property.Name()) {
			return false
		}
		name := property.Name()
		if (ast.IsIdentifier(name) || ast.IsStringLiteral(name)) && name.Text() == "apply" {
			if buildOnly ||
				!ast.IsPropertyAssignment(property) ||
				!ast.IsStringLiteral(property.Initializer()) ||
				property.Initializer().Text() != "build" {
				return false
			}
			buildOnly = true
		}
	}
	return buildOnly
}

type privateFunction struct {
	owner   *ast.Node
	name    *ast.Node
	callers []*ast.Node
	escapes bool
}

// A package script can share a module with a production handler. Only the module body, build hook and
// private helpers used exclusively as direct calls in those contexts establish who consumes the output.
// The TS asks isPackageToolingEntry(source.fileName), which reads the package files, so the file system comes first.
func ToolingConsoleContext(fileSystem vfs.FS, source *ast.SourceFile) func(node *ast.Node) bool {
	entry := sharedmisc.IsPackageToolingEntry(fileSystem, source.FileName()) &&
		!exportsWord.Test(source.Text()) &&
		!anyNode(tsx.Statements(source.AsNode()), func(statement *ast.Node) bool {
			return ast.IsExportDeclaration(statement) ||
				ast.IsExportAssignment(statement) ||
				maintanalysis.HasModifier(statement, ast.KindExportKeyword)
		})
	types := vitePluginTypes(source)
	if !entry && len(types) == 0 {
		return func(node *ast.Node) bool { return false }
	}
	privateFunctions := map[string]*privateFunction{}
	for _, statement := range tsx.Statements(source.AsNode()) {
		if maintanalysis.HasModifier(statement, ast.KindExportKeyword) {
			continue
		}
		if ast.IsFunctionDeclaration(statement) && statement.Name() != nil {
			privateFunctions[statement.Name().Text()] = &privateFunction{owner: statement, name: statement.Name(), callers: []*ast.Node{}}
		}
		if !ast.IsVariableStatement(statement) || statement.AsVariableStatement().DeclarationList.Flags&ast.NodeFlagsConst == 0 {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if ast.IsIdentifier(declaration.Name()) &&
				declaration.Initializer() != nil &&
				(ast.IsArrowFunction(declaration.Initializer()) || ast.IsFunctionExpression(declaration.Initializer())) {
				privateFunctions[declaration.Name().Text()] = &privateFunction{owner: declaration.Initializer(), name: declaration.Name(), callers: []*ast.Node{}}
			}
		}
	}
	buildContexts := map[*ast.Node]bool{}
	directContext := func(owner *ast.Node) bool {
		if owner == nil {
			return entry
		}
		if _, known := buildContexts[owner]; !known {
			buildContexts[owner] = returnedBuildHook(owner, types)
		}
		return buildContexts[owner]
	}
	maintanalysis.WalkNodes(source.AsNode(), func(node *ast.Node) {
		if !ast.IsIdentifier(node) {
			return
		}
		helper := privateFunctions[node.Text()]
		if helper == nil || node == helper.name {
			return
		}
		parent := tsx.Parent(node)
		if ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == node {
			helper.callers = append(helper.callers, parent)
		} else {
			helper.escapes = true
		}
	})
	toolOnly := map[*ast.Node]bool{}
	for _, helper := range privateFunctions {
		if helper.escapes || len(helper.callers) == 0 {
			continue
		}
		everyCallerDirect := true
		for _, call := range helper.callers {
			if !directContext(tsx.FindAncestor(call, ast.IsFunctionLike)) {
				everyCallerDirect = false
				break
			}
		}
		if everyCallerDirect {
			toolOnly[helper.owner] = true
		}
	}
	return func(node *ast.Node) bool {
		owner := tsx.FindAncestor(node, ast.IsFunctionLike)
		return directContext(owner) || (owner != nil && toolOnly[owner])
	}
}
