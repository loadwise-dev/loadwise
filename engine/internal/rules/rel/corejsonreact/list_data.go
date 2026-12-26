package corejsonreact

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const autosuggestModule = "react-autosuggest"

// Every read of the const array takes one element into its own JSX position, so React never receives the array
// and never reconciles its elements as siblings.
func readOnlyByIndex(call *ast.Node, typeChecker *checker.Checker) bool {
	declaration := call.Parent
	if !ast.IsVariableDeclaration(declaration) || !coresyntaxast.IsConstDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	statement := declaration.Parent.Parent
	scope := statement.Parent
	exported := tsx.HasModifier(statement, ast.KindExportKeyword)
	isModuleLevel := ast.IsSourceFile(scope) && ast.IsExternalModule(scope.AsSourceFile())
	if !ast.IsVariableStatement(statement) || exported || (!ast.IsBlock(scope) && !isModuleLevel) {
		return false
	}
	indexed := false
	for _, use := range coresyntaxast.ReferencesOf(declaration.Name(), scope, typeChecker) {
		if checksListSize(use) {
			continue
		}
		if !rendersOneElement(use) {
			return false
		}
		indexed = true
	}
	return indexed
}

// `{items[2]}` as a child or a prop value, but not a spread and not the value of a callback.
func rendersOneElement(use *ast.Node) bool {
	access := use.Parent
	if !ast.IsElementAccessExpression(access) || access.Expression() != use {
		return false
	}
	container := access.Parent
	if !ast.IsJsxExpression(container) || container.AsJsxExpression().DotDotDotToken != nil {
		return false
	}
	owner := container.Parent
	return ast.IsJsxAttribute(owner) || ast.IsJsxElement(owner) || ast.IsJsxFragment(owner)
}

// react-autosuggest takes what getSectionSuggestions returns as suggestion data and renders each one inside its
// own keyed item.
func isAutosuggestData(call *ast.Node, typeChecker *checker.Checker) bool {
	owner := tsx.FindAncestor(call.Parent, ast.IsFunctionLike)
	if owner == nil || !returnsDirectly(owner, call) {
		return false
	}
	if isSectionSuggestionsProp(owner.Parent, typeChecker) {
		return true
	}
	declaration := owner.Parent
	if !ast.IsVariableDeclaration(declaration) || !coresyntaxast.IsConstDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	// An importer of an exported getter can render what it returns as a list.
	if tsx.HasModifier(declaration.Parent.Parent, ast.KindExportKeyword) {
		return false
	}
	uses := coresyntaxast.ReferencesOf(declaration.Name(), ast.GetSourceFileOfNode(call).AsNode(), typeChecker)
	for _, use := range uses {
		if !isSectionSuggestionsProp(forwardedThrough(use), typeChecker) {
			return false
		}
	}
	return len(uses) > 0
}

// The attribute value that takes `use`: the reference itself, or an arrow that only calls it, as in
// `{section => name(section)}`.
func forwardedThrough(use *ast.Node) *ast.Node {
	call := use.Parent
	if ast.IsCallExpression(call) && call.Expression() == use && ast.IsArrowFunction(call.Parent) && call.Parent.Body() == call {
		return call.Parent.Parent
	}
	return call
}

func returnsDirectly(function, value *ast.Node) bool {
	parent := value.Parent
	for ast.IsParenthesizedExpression(parent) {
		value, parent = parent, parent.Parent
	}
	if ast.IsReturnStatement(parent) {
		return true
	}
	return ast.IsArrowFunction(function) && function.Body() == value
}

// The `{name}` of a `getSectionSuggestions={name}` attribute on react-autosuggest's component.
func isSectionSuggestionsProp(container *ast.Node, typeChecker *checker.Checker) bool {
	if container == nil || !ast.IsJsxExpression(container) || !ast.IsJsxAttribute(container.Parent) {
		return false
	}
	attribute := container.Parent
	name := attribute.Name()
	if !ast.IsIdentifier(name) || name.Text() != "getSectionSuggestions" {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(attribute.Parent.Parent.TagName())
	if symbol == nil || len(symbol.Declarations) != 1 || !ast.IsImportClause(symbol.Declarations[0]) {
		return false
	}
	specifier := symbol.Declarations[0].Parent.ModuleSpecifier()
	return ast.IsStringLiteral(specifier) && specifier.Text() == autosuggestModule
}
