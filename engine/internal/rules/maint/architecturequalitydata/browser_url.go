package architecturequalitydata

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Browser bundlers can replace the bare url package. UI imports alone are
// insufficient because the same module may also render on the server.
func browserURLImport(source *ast.SourceFile, call *ast.Node, bindings *fileBindings) bool {
	callee := call.Expression()
	if !ast.IsPropertyAccessExpression(callee) || !ast.IsIdentifier(callee.Expression()) ||
		bindings.declarationCounts["window"] != 0 || bindings.writtenNames["window"] || !readsLocationBefore(call) {
		return false
	}
	receiver := callee.Expression().Text()
	ui := sharedmisc.HasUseClientDirective(source)
	bareImport := false
	for _, statement := range tsx.Statements(source.AsNode()) {
		module, ok := runtimeModuleName(statement, false)
		if !ok || !ast.IsImportDeclaration(statement) {
			continue
		}
		if strings.HasPrefix(module, "node:") {
			return false
		}
		if module == "react" {
			ui = true
		}
		if clause := statement.AsImportDeclaration().ImportClause; module == "url" && clause != nil {
			named := clause.AsImportClause().NamedBindings
			if clause.Name() != nil && clause.Name().Text() == receiver ||
				named != nil && ast.IsNamespaceImport(named) && named.Name().Text() == receiver {
				bareImport = true
			}
		}
	}
	return ui && bareImport
}

// Require a direct read in an earlier initializer. Guarded reads and reads
// inside callbacks give no evidence about where this call runs.
func readsLocationBefore(call *ast.Node) bool {
	owner := tsx.FindAncestor(call, ast.IsFunctionLike)
	if owner == nil || owner.Body() == nil || !ast.IsBlock(owner.Body()) {
		return false
	}
	for _, statement := range tsx.Statements(owner.Body()) {
		if statement.End() > call.Pos() {
			break
		}
		if !ast.IsVariableStatement(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			value := declaration.Initializer()
			if value == nil || value.LoadFlags()&ast.NodeFlagsOptionalChain != 0 {
				continue
			}
			if readsLocation(value) || ast.IsCallExpression(value) && slices.ContainsFunc(tsx.Arguments(value), readsLocation) {
				return true
			}
		}
	}
	return false
}

func readsLocation(expression *ast.Node) bool {
	path, ok := coresyntaxast.MemberPath(expression)
	return ok && expression.LoadFlags()&ast.NodeFlagsOptionalChain == 0 &&
		(path == "window.location" || strings.HasPrefix(path, "window.location."))
}
