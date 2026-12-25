package corejsonreact

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Virtual DOM libraries whose `h` a classic JSX factory can name. None of them is React.
var otherVirtualDOMModules = jsre.MustCompile(`^(?:mithril(?:/.*)?|hyperapp|snabbdom(?:/.*)?|virtual-dom(?:/.*)?|hyperscript|@cycle/dom)$`, "")

// otherVirtualDOMFactory is the module that the file imports its classic JSX factory from, when that module is a
// virtual DOM other than React; "" otherwise.
func otherVirtualDOMFactory(file *ast.SourceFile, options *core.CompilerOptions) string {
	factory := ast.GetPragmaArgument(ast.GetPragmaFromSourceFile(file, "jsx"), "factory")
	if factory == "" && options != nil && options.Jsx == core.JsxEmitReact {
		factory = options.JsxFactory
	}
	root, _, _ := strings.Cut(factory, ".")
	if root == "" {
		return ""
	}
	for _, statement := range tsx.Statements(file.AsNode()) {
		if !ast.IsImportDeclaration(statement) || !ast.IsStringLiteral(statement.ModuleSpecifier()) {
			continue
		}
		module := statement.ModuleSpecifier().Text()
		if otherVirtualDOMModules.Test(module) && importsName(statement, root) {
			return module
		}
	}
	return ""
}

// importsName: the import declaration binds the local name to a value.
func importsName(statement *ast.Node, name string) bool {
	clause := statement.AsImportDeclaration().ImportClause
	if clause == nil || clause.IsTypeOnly() {
		return false
	}
	if clause.Name() != nil && clause.Name().Text() == name {
		return true
	}
	bindings := clause.AsImportClause().NamedBindings
	switch {
	case bindings == nil:
		return false
	case ast.IsNamespaceImport(bindings):
		return bindings.Name().Text() == name
	}
	for _, element := range bindings.Elements() {
		if !element.IsTypeOnly() && element.Name().Text() == name {
			return true
		}
	}
	return false
}
