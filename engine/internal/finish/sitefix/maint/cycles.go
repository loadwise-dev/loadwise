package maint

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// cycles.ts: an import whose names are only used as types becomes `import type`, which is erased at compile time and
// so removes that edge from the runtime cycle.

func importLiteralAt(entry *sitefix.File, location *jsv.Object) *ast.Node {
	line, lineOK := location.Number("line")
	column, columnOK := location.Number("column")
	if !lineOK || !columnOK || !(line >= 1 && line <= float64(len(entry.LineStarts))) || line != float64(int(line)) ||
		column != float64(int(column)) {
		return nil
	}
	offset := sitefix.OffsetAt(entry, int(line), int(column))
	for _, statement := range tsx.Statements(entry.Source.AsNode()) {
		if statement.Kind == ast.KindImportDeclaration && start(statement.AsImportDeclaration().ModuleSpecifier) == offset {
			return statement
		}
	}
	return nil
}

func bindingNames(clause *ast.Node) []*ast.Node {
	var names []*ast.Node
	if name := clause.Name(); name != nil {
		names = append(names, name)
	}
	bound := clause.AsImportClause().NamedBindings
	if bound != nil && bound.Kind == ast.KindNamespaceImport {
		names = append(names, bound.Name())
	}
	if bound != nil && bound.Kind == ast.KindNamedImports {
		for _, element := range bound.Elements() {
			names = append(names, element.Name())
		}
	}
	return names
}

func propertyKey(identifier *ast.Node) bool {
	owner := identifier.Parent
	switch owner.Kind {
	case ast.KindPropertyAccessExpression, ast.KindPropertyAssignment, ast.KindPropertyDeclaration,
		ast.KindPropertySignature, ast.KindMethodDeclaration, ast.KindMethodSignature:
		return owner.Name() == identifier
	}
	return false
}

// inTypePosition: a class's `extends` clause is typed as an expression with type arguments but evaluates it at run time.
func inTypePosition(identifier *ast.Node) bool {
	typeNode := tsx.FindAncestor(identifier, ast.IsTypeNode)
	if typeNode == nil {
		return false
	}
	if typeNode.Kind == ast.KindExpressionWithTypeArguments && typeNode.Parent.Kind == ast.KindHeritageClause {
		clause := typeNode.Parent
		return !(clause.AsHeritageClause().Token == ast.KindExtendsKeyword && ast.IsClassLike(clause.Parent))
	}
	return true
}

// typeOnlyUse: every other mention of the names sits in a type position. Decorator metadata can turn parameter types
// into runtime references, so files with decorators are left alone.
func (r *run) typeOnlyUse(entry *sitefix.File, declaration *ast.Node, names []*ast.Node) bool {
	wanted := map[string]bool{}
	for _, name := range names {
		wanted[name.Text()] = true
	}
	runtime, seenJsx, seenFragment := false, false, false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if runtime || node == declaration {
			return
		}
		if node.Kind == ast.KindJsxFragment {
			seenFragment = true
		}
		if node.Kind == ast.KindJsxElement || node.Kind == ast.KindJsxSelfClosingElement {
			seenJsx = true
		}
		if node.Kind == ast.KindDecorator {
			runtime = true
		} else if ast.IsIdentifier(node) && wanted[node.Text()] && !propertyKey(node) && !inTypePosition(node) {
			runtime = true
		} else {
			forEachChild(node, visit)
		}
	}
	visit(entry.Source.AsNode())
	if runtime {
		return false
	}
	if !seenJsx && !seenFragment {
		return true
	}
	factories := maintanalysis.JsxFactoryNames(entry.Source, r.projectOptions(entry), seenFragment)
	for _, name := range names {
		if factories.Has(name.Text()) {
			return false
		}
	}
	return true
}

// projectOptions is project-options.ts projectOptions: the options of the file's nearest tsconfig, or none.
func (r *run) projectOptions(entry *sitefix.File) *core.CompilerOptions {
	if r.options.Project != nil {
		if options := r.options.Project.CompilerOptions(entry.Absolute); options != nil {
			return options
		}
	}
	return &core.CompilerOptions{}
}

func (r *run) typeImportEdit(entry *sitefix.File, location *jsv.Object) (sitefix.Edit, bool) {
	declaration := importLiteralAt(entry, location)
	if declaration == nil {
		return sitefix.Edit{}, false
	}
	clause := declaration.AsImportDeclaration().ImportClause
	if clause == nil || clause.IsTypeOnly() {
		return sitefix.Edit{}, false
	}
	names := bindingNames(clause)
	if len(names) == 0 || !r.typeOnlyUse(entry, declaration, names) {
		return sitefix.Edit{}, false
	}
	// A default import plus named imports cannot be written as one `import type`.
	bound := clause.AsImportClause().NamedBindings
	if clause.Name() != nil && bound != nil {
		return sitefix.Edit{}, false
	}
	// Inline `type` markers are not allowed inside `import type { ... }`.
	if bound != nil && bound.Kind == ast.KindNamedImports {
		for _, element := range bound.Elements() {
			if element.IsTypeOnly() {
				return sitefix.Edit{}, false
			}
		}
	}
	declarationStart := start(declaration)
	if slice(entry.Text, declarationStart, declarationStart+len("import")) != "import" {
		return sitefix.Edit{}, false
	}
	at := declarationStart + len("import")
	return sitefix.Edit{Start: at, End: at, NewText: " type"}, true
}

func (r *run) dependencyCycle(input sitefix.Input) *sitefix.Result {
	locations := []*jsv.Object{input.Finding}
	if related, ok := input.Finding.Array("related"); ok {
		for _, item := range related {
			if location, ok := item.(*jsv.Object); ok {
				locations = append(locations, location)
			}
		}
	}
	for _, location := range locations {
		file, _ := location.Get("file").(string)
		if file == "" || !typeScriptSource.MatchString(file) {
			continue
		}
		entry := input.Load.Load(file)
		if entry == nil || entry.Source == nil {
			continue
		}
		if edit, ok := r.typeImportEdit(entry, location); ok {
			return &sitefix.Result{
				Targets:        []sitefix.Target{{File: file, Edits: []sitefix.Edit{edit}}},
				RequiresReview: true,
				Note:           "The imported names are only used as types, so this import is erased and the cycle no longer loads at run time.",
			}
		}
	}
	return nil
}
