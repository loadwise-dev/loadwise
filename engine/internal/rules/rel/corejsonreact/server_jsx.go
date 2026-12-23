package corejsonreact

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

// HTML renderers serialize the list once. Client-side renderers still reconcile
// by key, even if another part of the file also renders server HTML.
func usesServerJSX(context *rule.Context, project string) bool {
	file := context.File
	if project == "" && ast.GetPragmaFromSourceFile(file, "jsximportsource") == nil {
		return usesStringFactory(context)
	}
	runtime := ast.GetJSXImplicitImportBase(&core.CompilerOptions{JsxImportSource: project}, file)
	if runtime == "" || runtime == "react" || runtime == "preact" || runtime == "hono/jsx/dom" || isClientComponent(file) {
		return false
	}
	hono, keyed := rendererImports(file)
	if keyed {
		return false
	}
	if runtime == "@kitajs/html" || runtime == "hono/jsx" {
		return true
	}
	return hono && wrapsHonoRuntime(context, runtime)
}

// With classic JSX a serializer receives every prop, so adding a key can
// change the output. Require a resolved string result, not a factory name.
func usesStringFactory(context *rule.Context) bool {
	if context.Program == nil || context.Program.Options == nil || context.Checker == nil {
		return false
	}
	options := context.Program.Options
	file := context.File
	if options.Jsx != core.JsxEmitReact || options.JsxFactory == "" || ast.GetPragmaFromSourceFile(file, "jsx") != nil ||
		ast.GetPragmaFromSourceFile(file, "jsxruntime") != nil || isClientComponent(file) {
		return false
	}
	if _, keyed := rendererImports(file); keyed {
		return false
	}
	const meaning = ast.SymbolFlagsValue | ast.SymbolFlagsAlias
	binding := context.Checker.ResolveName(options.JsxFactory, file.AsNode(), meaning, true)
	if binding == nil || len(binding.Declarations) != 1 || !ast.IsImportSpecifier(binding.Declarations[0]) ||
		ast.IsTypeOnlyImportDeclaration(binding.Declarations[0]) {
		return false
	}
	target := context.Checker.GetAliasedSymbol(binding)
	if target == nil || len(target.Declarations) != 1 {
		return false
	}
	factory := target.Declarations[0]
	if !ast.IsFunctionDeclaration(factory) || factory.Body() == nil || factory.Type() == nil || factory.Type().Kind != ast.KindStringKeyword {
		return false
	}
	// A nested binding may replace the configured factory at the JSX site.
	found, shadowed := false, false
	relmisc.WalkNodes(file.AsNode(), func(node *ast.Node) bool {
		if isJsxItem(node) {
			found = true
			shadowed = context.Checker.ResolveName(options.JsxFactory, node, meaning, true) != binding
		}
		return shadowed
	}, nil)
	return found && !shadowed
}

// A renderer path can be an alias. Only follow the compiler's existing JSX
// resolution. An unrelated import or re-export doesn't prove which factory runs.
func wrapsHonoRuntime(context *rule.Context, runtime string) bool {
	if context.Program == nil || context.Program.TS == nil || context.Checker == nil {
		return false
	}
	program := context.Program.TS
	file := context.File
	module, specifier := program.GetJSXRuntimeImportSpecifier(file.Path())
	if specifier == nil || module != runtime+"/jsx-runtime" {
		return false
	}
	resolved := program.GetResolvedModuleFromModuleSpecifier(file, specifier)
	if !resolved.IsResolved() {
		return false
	}
	wrapper := program.GetSourceFile(resolved.ResolvedFileName)
	if wrapper == nil || len(wrapper.Diagnostics()) != 0 {
		return false
	}
	if _, keyed := rendererImports(wrapper); keyed {
		return false
	}
	exports := context.Checker.GetSymbolAtLocation(wrapper.AsNode())
	if exports == nil || exports.Exports[ast.InternalSymbolNameExportStar] != nil {
		return false
	}
	return honoFactory(exports, "jsx", context.Checker) &&
		(exports.Exports["jsxs"] == nil || honoFactory(exports, "jsxs", context.Checker))
}

const honoRuntime = "hono/jsx/jsx-runtime"

func honoFactory(exports *ast.Symbol, name string, typeChecker *checker.Checker) bool {
	symbol := exports.Exports[name]
	if symbol == nil || len(symbol.Declarations) != 1 {
		return false
	}
	declaration := symbol.Declarations[0]
	if ast.IsExportSpecifier(declaration) {
		statement := declaration.Parent.Parent
		if declaration.IsTypeOnly() || statement.IsTypeOnly() {
			return false
		}
		module := statement.ModuleSpecifier()
		original := declaration.PropertyNameOrName().Text()
		if module == nil {
			// jsxs may be a local alias of the verified single-child factory.
			target := typeChecker.GetExportSpecifierLocalTargetSymbol(declaration)
			return name == "jsxs" && target != nil && len(target.Declarations) == 1 &&
				target.Declarations[0] == exports.Exports["jsx"].Declarations[0]
		}
		return ast.IsStringLiteral(module) && module.Text() == honoRuntime && original == name
	}
	if !ast.IsVariableDeclaration(declaration) || !coresyntaxast.IsConstDeclaration(declaration) ||
		declaration.Initializer() == nil || !ast.IsArrowFunction(declaration.Initializer()) {
		return false
	}
	results := returnedFrom(declaration.Initializer())
	return len(results) == 1 && callsHonoFactory(results[0], typeChecker)
}

func callsHonoFactory(result *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(result) || !ast.IsIdentifier(result.Expression()) {
		return false
	}
	binding := typeChecker.GetSymbolAtLocation(result.Expression())
	if binding == nil || len(binding.Declarations) != 1 {
		return false
	}
	imported := binding.Declarations[0]
	if !ast.IsImportSpecifier(imported) || imported.IsTypeOnly() || imported.PropertyNameOrName().Text() != "jsx" {
		return false
	}
	clause := imported.Parent.Parent
	module := clause.Parent.ModuleSpecifier()
	return !clause.IsTypeOnly() && ast.IsStringLiteral(module) && module.Text() == honoRuntime
}

func rendererImports(file *ast.SourceFile) (hono, keyed bool) {
	for _, dependency := range file.Imports() {
		module := dependency.Text()
		root, _, _ := strings.Cut(module, "/")
		switch root {
		case "react", "react-dom", "react-native", "preact":
			return false, true
		}
		switch module {
		case "hono/jsx/dom":
			return false, true
		case "hono/jsx", "hono/jsx/dom/server":
			hono = true
		}
	}
	return hono, false
}
