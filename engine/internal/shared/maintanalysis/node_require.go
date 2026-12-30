package maintanalysis

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func IsImportMetaUrl(expression *ast.Node) bool {
	expression = ast.SkipOuterExpressions(expression, ast.OEKAll)
	if !ast.IsAccessExpression(expression) {
		return false
	}
	name := ast.GetElementOrPropertyAccessName(expression)
	if name == nil || name.Text() != "url" {
		return false
	}
	target := ast.SkipOuterExpressions(expression.Expression(), ast.OEKAll)
	return ast.IsMetaProperty(target) &&
		target.AsMetaProperty().KeywordToken == ast.KindImportKeyword &&
		target.Name().Text() == "meta"
}

var moduleNames = jskit.NewSet("node:module", "module")

func addImportedFactories(factories *jskit.Set[string], clause *ast.Node) {
	importClause := clause.AsImportClause()
	if importClause.IsTypeOnly() {
		return
	}
	if importClause.Name() != nil {
		factories.Add(importClause.Name().Text() + ".createRequire")
	}
	bindings := importClause.NamedBindings
	if bindings == nil {
		return
	}
	if ast.IsNamespaceImport(bindings) {
		factories.Add(bindings.Name().Text() + ".createRequire")
		return
	}
	for _, item := range bindings.AsNamedImports().Elements.Nodes {
		specifier := item.AsImportSpecifier()
		imported := specifier.PropertyName
		if imported == nil {
			imported = specifier.Name()
		}
		if !specifier.IsTypeOnly && imported.Text() == "createRequire" {
			factories.Add(specifier.Name().Text())
		}
	}
}

func addRequiredFactories(factories *jskit.Set[string], declaration *ast.Node, shadowed func(name *ast.Node) bool) {
	name, initializer := declaration.Name(), declaration.Initializer()
	if initializer == nil || !ast.IsCallExpression(initializer) {
		return
	}
	expression, args := initializer.Expression(), initializer.Arguments()
	if !ast.IsIdentifier(expression) || expression.Text() != "require" || shadowed(expression) {
		return
	}
	if len(args) != 1 || !ast.IsStringLiteralLike(args[0]) || !moduleNames.Has(args[0].Text()) {
		return
	}
	if ast.IsIdentifier(name) {
		factories.Add(name.Text() + ".createRequire")
	}
	if !ast.IsObjectBindingPattern(name) {
		return
	}
	for _, item := range name.AsBindingPattern().Elements.Nodes {
		element := item.AsBindingElement()
		key := element.PropertyName
		if key == nil {
			key = element.Name()
		}
		if ast.IsIdentifier(key) && key.Text() == "createRequire" && ast.IsIdentifier(element.Name()) {
			factories.Add(element.Name().Text())
		}
	}
}

// RequireFactoryNames: shadowed may be nil (TS: optional parameter).
func RequireFactoryNames(source *ast.SourceFile, shadowed func(name *ast.Node) bool) *jskit.Set[string] {
	factories := jskit.NewSet[string]()
	if !strings.Contains(source.Text(), "createRequire") {
		return factories
	}
	for _, statement := range tsx.Statements(source.AsNode()) {
		if ast.IsImportDeclaration(statement) && ast.IsStringLiteral(statement.AsImportDeclaration().ModuleSpecifier) {
			declaration := statement.AsImportDeclaration()
			if declaration.ImportClause != nil && moduleNames.Has(declaration.ModuleSpecifier.Text()) {
				addImportedFactories(factories, declaration.ImportClause)
			}
		}
		if shadowed == nil || !ast.IsVariableStatement(statement) ||
			statement.AsVariableStatement().DeclarationList.LoadFlags()&ast.NodeFlagsConst == 0 {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			addRequiredFactories(factories, declaration, shadowed)
		}
	}
	return factories
}

func IsRequireFactory(call *ast.Node, names *jskit.Set[string]) bool {
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if ast.IsIdentifier(callee) {
		return names.Has(callee.Text())
	}
	if !ast.IsAccessExpression(callee) || !ast.IsIdentifier(callee.Expression()) {
		return false
	}
	name := ast.GetElementOrPropertyAccessName(callee)
	return name != nil && names.Has(callee.Expression().Text()+"."+name.Text())
}

// IsFileRequireBinding: a top-level ESM require created for this exact file has Node's ordinary relative resolution.
func IsFileRequireBinding(name *ast.Node) bool {
	declaration := name.Parent
	if !ast.IsVariableDeclaration(declaration) || declaration.Name() != name {
		return false
	}
	list := declaration.Parent
	if !ast.IsVariableDeclarationList(list) || list.LoadFlags()&ast.NodeFlagsConst == 0 || !ast.IsSourceFile(list.Parent.Parent) {
		return false
	}
	if declaration.Initializer() == nil {
		return false
	}
	call := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	return ast.IsCallExpression(call) &&
		len(call.Arguments()) == 1 &&
		IsImportMetaUrl(call.Arguments()[0]) &&
		IsRequireFactory(call, RequireFactoryNames(list.Parent.Parent.AsSourceFile(), nil))
}
