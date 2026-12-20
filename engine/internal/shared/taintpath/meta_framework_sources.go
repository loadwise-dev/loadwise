// Port of lib/security/taint/meta-framework-sources.ts.
package taintpath

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// SvelteKit and Nuxt/h3 entry points, recognised from file conventions and how handlers are exported
// or registered. The request containers they read stay in sources.ts.

// ExportedLocal is exportedLocal: the local binding an export-list entry names: the specifier's own symbol is an
// alias. nil when undefined.
func ExportedLocal(reference *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	symbol := typeChecker.GetSymbolAtLocation(reference)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		return typeChecker.GetAliasedSymbol(symbol)
	}
	return symbol
}

// localBindingResult is the `{ name, declaration }` localBinding returns.
type localBindingResult struct {
	name        *ast.Node
	declaration *ast.Node
}

// localBinding is the name and declaration of `function name() {}` or `const name = () => {}`.
func localBinding(fn *ast.Node) *localBindingResult {
	if ast.IsFunctionDeclaration(fn) {
		if fn.Name() == nil {
			return nil
		}
		return &localBindingResult{name: fn.Name(), declaration: fn}
	}
	declaration := tsx.Parent(fn)
	if ast.IsVariableDeclaration(declaration) && tsx.Unreparse(declaration.Initializer()) == fn && ast.IsIdentifier(declaration.Name()) {
		return &localBindingResult{name: declaration.Name(), declaration: declaration}
	}
	return nil
}

// listedExportNames are the names under which `export { local }` or `export { local as name }` publishes the declaration.
func listedExportNames(name *ast.Node, declaration *ast.Node, typeChecker *checker.Checker) []string {
	var names []string
	for _, statement := range tsx.Statements(ast.GetSourceFileOfNode(name).AsNode()) {
		if !ast.IsExportDeclaration(statement) {
			continue
		}
		exportDeclaration := statement.AsExportDeclaration()
		if exportDeclaration.ModuleSpecifier != nil || exportDeclaration.IsTypeOnly {
			continue
		}
		clause := exportDeclaration.ExportClause
		if clause == nil || !ast.IsNamedExports(clause) {
			continue
		}
		for _, element := range clause.Elements() {
			if element.AsExportSpecifier().IsTypeOnly {
				continue
			}
			local := element.AsExportSpecifier().PropertyName
			if local == nil {
				local = element.Name()
			}
			if ast.IsIdentifier(local) && local.Text() == name.Text() {
				if symbol := ExportedLocal(local, typeChecker); symbol != nil && symbol.ValueDeclaration == declaration {
					names = append(names, element.Name().Text())
				}
			}
		}
	}
	return names
}

// someReference: every identifier of the file that refers to the binding, other than its own name.
func someReference(binding *localBindingResult, matches func(reference *ast.Node) bool) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		return (ast.IsIdentifier(node) && node != binding.name && node.Text() == binding.name.Text() && matches(node)) ||
			tsx.ForEachChildUntil(node, visit)
	}
	return visit(ast.GetSourceFileOfNode(binding.name).AsNode())
}

// SvelteKit server modules: `+server` exports verb handlers, `+page.server` and `+layout.server`
// export `load`, and `+page.server` exports form `actions`. A universal `+page.ts` or `+layout.ts`
// `load` is also bundled for the browser, so it is reported apart: only rules whose sink it can
// reach on the server during the first render read it.
var svelteKitFile = jsre.MustCompile(`(?:^|[/\\])\+(server|page\.server|layout\.server|page|layout)\.[cm]?[jt]s$`, "")

func isSvelteKitEndpointName(name string) bool {
	switch name {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS", "fallback":
		return true
	}
	return false
}

// isActionsObject is whether the object literal is the module's `actions` export, possibly with `satisfies Actions`.
func isActionsObject(literal *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsObjectLiteralExpression(literal) {
		return false
	}
	value := literal
	for ast.IsSatisfiesExpression(value.Parent) || ast.IsAsExpression(value.Parent) || ast.IsParenthesizedExpression(value.Parent) {
		value = value.Parent
	}
	declaration := value.Parent
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() != value {
		return false
	}
	if !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	if declaration.Name().Text() == "actions" && ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsExport != 0 {
		return true
	}
	return slices.Contains(listedExportNames(declaration.Name(), declaration, typeChecker), "actions")
}

// wrappedReference follows a named handler through expression wrappers without changing the referenced binding.
func wrappedReference(reference *ast.Node) *ast.Node {
	value := reference
	for value.Parent != nil && ast.SkipOuterExpressions(value.Parent, ast.OEKAll) == reference {
		value = value.Parent
	}
	return value
}

// isSvelteKitAction is an entry of the `actions` export: written inline, or a function declared apart and named there
// (`{ default: save }` or `{ save }`).
func isSvelteKitAction(fn *ast.Node, typeChecker *checker.Checker) bool {
	member := tsx.Parent(fn)
	if ast.IsMethodDeclaration(fn) {
		member = fn
	}
	if ast.IsMethodDeclaration(member) || (ast.IsPropertyAssignment(member) && tsx.Unreparse(member.Initializer()) == fn) {
		return isActionsObject(member.Parent, typeChecker)
	}
	binding := localBinding(fn)
	return binding != nil && someReference(binding, func(reference *ast.Node) bool {
		value := wrappedReference(reference)
		parent := value.Parent
		shorthand := ast.IsShorthandPropertyAssignment(parent)
		if !shorthand && !(ast.IsPropertyAssignment(parent) && parent.Initializer() == value) {
			return false
		}
		var symbol *ast.Symbol
		if shorthand {
			symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
		} else {
			symbol = typeChecker.GetSymbolAtLocation(reference)
		}
		return symbol != nil && symbol.ValueDeclaration == binding.declaration && isActionsObject(parent.Parent, typeChecker)
	})
}

// svelteKitHandler is `'server'` for a handler of a SvelteKit server module, `'universal'` for the `load` of a
// universal page or layout module, or "" (undefined). `exported` is the name an `export` modifier gives it ("" when
// undefined); an export list (`export { handler as GET }`) counts too.
func svelteKitHandler(fn *ast.Node, exported string, typeChecker *checker.Checker) string {
	match := svelteKitFile.Exec(ast.GetSourceFileOfNode(fn).FileName())
	if match == nil {
		return ""
	}
	module, _ := match.Group(1)
	if module == "" {
		return ""
	}
	var binding *localBindingResult
	if exported == "" {
		binding = localBinding(fn)
	}
	names := []string{exported}
	if binding != nil {
		names = listedExportNames(binding.name, binding.declaration, typeChecker)
	}
	if module == "page" || module == "layout" {
		if slices.Contains(names, "load") {
			return "universal"
		}
		return ""
	}
	if module == "server" {
		if slices.ContainsFunc(names, func(name string) bool { return name != "" && isSvelteKitEndpointName(name) }) {
			return "server"
		}
		return ""
	}
	if slices.Contains(names, "load") {
		return "server"
	}
	if module == "page.server" && isSvelteKitAction(fn, typeChecker) {
		return "server"
	}
	return ""
}

var nuxtServerFile = jsre.MustCompile(`(?:^|[/\\])server[/\\](?:api|routes|middleware)[/\\]`, "")

func isEventHandlerFactoryName(name string) bool {
	switch name {
	case "defineEventHandler", "eventHandler", "defineCachedEventHandler":
		return true
	}
	return false
}

func isH3Module(module string) bool {
	return module == "h3" || module == "nitropack"
}

// isNuxtAutoImport: Nuxt and Nitro auto-import h3 helpers, so the name has no import (or comes from `#imports`). The
// name must not be declared in the project's own code, the file must be a Nitro server route or
// middleware, and the call must sit inside an event handler. hasModule is false for an undefined module.
func isNuxtAutoImport(identifier *ast.Node, module string, hasModule bool, typeChecker *checker.Checker) bool {
	if hasModule && module != "#imports" {
		return false
	}
	if !nuxtServerFile.Test(ast.GetSourceFileOfNode(identifier).FileName()) {
		return false
	}
	if !hasModule && hasProjectDeclaration(identifier, typeChecker) {
		return false
	}
	return insideEventHandler(identifier, typeChecker)
}

var generatedTypesDirectory = jsre.MustCompile(`(?:^|[/\\])\.(?:nuxt|nitro)[/\\]`, "")

// hasProjectDeclaration: Nuxt and Nitro generate the auto-import globals into `.d.ts` files under `.nuxt/` or `.nitro/`;
// any other declaration, including a project's own ambient one, is not h3's helper.
func hasProjectDeclaration(identifier *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil {
		return false
	}
	return slices.ContainsFunc(symbol.Declarations, func(declaration *ast.Node) bool {
		file := ast.GetSourceFileOfNode(declaration)
		return !file.IsDeclarationFile || !generatedTypesDirectory.Test(file.FileName())
	})
}

// isEventHandlerFactory: `defineEventHandler(...)` auto-imported, or imported from h3 under any local name.
func isEventHandlerFactory(callee *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(callee) {
		return false
	}
	binding := securitybindings.ImportedFrom(callee, typeChecker)
	if binding != nil {
		name := callee.Text()
		if binding.Exported != nil {
			name = *binding.Exported
		}
		return (isH3Module(binding.Module) || binding.Module == "#imports") && isEventHandlerFactoryName(name)
	}
	return isEventHandlerFactoryName(callee.Text()) && !hasProjectDeclaration(callee, typeChecker)
}

func isEventHandlerCall(call *ast.Node, typeChecker *checker.Checker) bool {
	return ast.IsCallExpression(call) && isEventHandlerFactory(ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()), ast.OEKAll), typeChecker)
}

// isPassedToEventHandler: a handler declared apart and passed by name: `export default defineEventHandler(handler)`.
func isPassedToEventHandler(fn *ast.Node, typeChecker *checker.Checker) bool {
	binding := localBinding(fn)
	return binding != nil && someReference(binding, func(reference *ast.Node) bool {
		argument := wrappedReference(reference)
		call := argument.Parent
		if !isEventHandlerCall(call, typeChecker) || !slices.Contains(callArguments(call), argument) {
			return false
		}
		symbol := typeChecker.GetSymbolAtLocation(reference)
		return symbol != nil && symbol.ValueDeclaration == binding.declaration
	})
}

func insideEventHandler(node *ast.Node, typeChecker *checker.Checker) bool {
	for current := node.Parent; current != nil; current = current.Parent {
		if !ast.IsFunctionLike(current) {
			continue
		}
		call := tsx.Parent(current)
		if isEventHandlerCall(call, typeChecker) && slices.Contains(callArguments(call), current) {
			return true
		}
		if isPassedToEventHandler(current, typeChecker) {
			return true
		}
	}
	return false
}

// h3Helper is the h3 helper a call invokes: imported from `h3` or `nitropack` (by name or through a namespace
// import such as `h3.getQuery`), or auto-imported by Nuxt. ok is false for the TS `undefined`.
func h3Helper(call *ast.Node, typeChecker *checker.Checker) (helper string, ok bool) {
	callee := ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()), ast.OEKAll)
	if ast.IsPropertyAccessExpression(callee) {
		namespace := securitybindings.ImportedFrom(ast.SkipOuterExpressions(tsx.Unreparse(callee.Expression()), ast.OEKAll), typeChecker)
		if namespace != nil && namespace.Exported != nil && *namespace.Exported == "*" && isH3Module(namespace.Module) {
			return callee.Name().Text(), true
		}
		return "", false
	}
	if !ast.IsIdentifier(callee) {
		return "", false
	}
	binding := securitybindings.ImportedFrom(callee, typeChecker)
	explicit := binding != nil && isH3Module(binding.Module)
	bindingModule := ""
	if binding != nil {
		bindingModule = binding.Module
	}
	if !explicit && !isNuxtAutoImport(callee, bindingModule, binding != nil, typeChecker) {
		return "", false
	}
	if binding != nil && binding.Exported != nil {
		return *binding.Exported, true
	}
	return callee.Text(), true
}
