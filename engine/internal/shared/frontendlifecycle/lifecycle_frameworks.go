// Port of lib/performance/frontend/lifecycle-frameworks.ts.
package frontendlifecycle

// Where Svelte, Solid, Lit and React Native lifecycle code comes from: the modules, the hooks that start
// per-component work and the hooks that tear it down. Every hook is resolved through its import.

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/callsyntax"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsql"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// MountFramework is the TS type MountFramework.
type MountFramework string

const (
	MountFrameworkSvelte MountFramework = "svelte"
	MountFrameworkSolid  MountFramework = "solid"
)

// Never mutated after initialisation.
var svelteModules = []string{"svelte"}
var solidModules = []string{"solid-js"}
var litModules = []string{"lit", "lit-element", "@lit/reactive-element"}

const reactNativeModule = "react-native"

var svelteMountHooks = jskit.NewSet("onMount")
var solidMountHooks = jskit.NewSet("onMount", "createEffect", "createRenderEffect")
var svelteUnmountHooks = jskit.NewSet("onDestroy")
var solidUnmountHooks = jskit.NewSet("onCleanup")
var litBaseClasses = jskit.NewSet("LitElement", "ReactiveElement")

// Lit runs these once per attach to the document; disconnectedCallback is their teardown.
// Never mutated after initialisation.
var LIT_SETUP_METHODS = jskit.NewSet("connectedCallback", "firstUpdated")

// Svelte 5 runes are compiler globals that exist in component scripts and rune modules.
var svelteRuneModule = jsre.MustCompile(`\.svelte(?:\.loadwise-script)?\.[cm]?[jt]sx?$`, "i")
var svelteEffectRunes = jskit.NewSet("$effect", "$effect.pre")

// MountHook is the TS object { framework, hook } of frameworkMountHook.
type MountHook struct {
	Framework MountFramework
	Hook      string
}

// importedHook is `importedName(...)` read as a truthy string: an empty name is as falsy as undefined.
func importedHook(expression *ast.Node, checkerAdapter *checker.Checker, modules []string) (string, bool) {
	name, ok := collections.ImportedName(expression, checkerAdapter, modules)
	return name, ok && name != ""
}

// declarationsAllInDeclarationFiles is `declarations.every((declaration) => declaration.getSourceFile().isDeclarationFile)`.
func declarationsAllInDeclarationFiles(declarations []*ast.Node) bool {
	for _, declaration := range declarations {
		if !ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
			return false
		}
	}
	return true
}

// A global from a declaration file that no import or local function shadows.
func isAmbientGlobal(callee *ast.Node, checkerAdapter *checker.Checker) bool {
	target := callsyntax.SkipOuterExpressions(callee)
	if !ast.IsIdentifier(target) || importedFrom(target, checkerAdapter) {
		return false
	}
	var declarations []*ast.Node
	if symbol := checkerAdapter.GetSymbolAtLocation(target); symbol != nil {
		declarations = symbol.Declarations
	}
	return len(declarations) > 0 && declarationsAllInDeclarationFiles(declarations)
}

// React Native declares its own timer globals instead of lib.dom, so `setInterval` there resolves to
// an ambient declaration rather than the browser's.
func IsTimerGlobal(callee *ast.Node, checkerAdapter *checker.Checker) bool {
	if collections.IsBrowserGlobal(callee, checkerAdapter) {
		return true
	}
	return requestsql.ImportsModule(ast.GetSourceFileOfNode(callee), reactNativeModule) && isAmbientGlobal(callee, checkerAdapter)
}

// `onMount(...)` from svelte, `onMount`/`createEffect`/`createRenderEffect` from solid-js.
func FrameworkMountHook(call *ast.Node, checkerAdapter *checker.Checker) *MountHook {
	if svelteHook, ok := importedHook(call.Expression(), checkerAdapter, svelteModules); ok && svelteMountHooks.Has(svelteHook) {
		return &MountHook{Framework: MountFrameworkSvelte, Hook: svelteHook}
	}
	if solidHook, ok := importedHook(call.Expression(), checkerAdapter, solidModules); ok && solidMountHooks.Has(solidHook) {
		return &MountHook{Framework: MountFrameworkSolid, Hook: solidHook}
	}
	return nil
}

func IsFrameworkUnmountHook(call *ast.Node, checkerAdapter *checker.Checker) bool {
	if svelteHook, ok := importedHook(call.Expression(), checkerAdapter, svelteModules); ok && svelteUnmountHooks.Has(svelteHook) {
		return true
	}
	solidHook, ok := collections.ImportedName(call.Expression(), checkerAdapter, solidModules)
	return ok && solidUnmountHooks.Has(solidHook)
}

// `$effect(() => ...)` or `$effect.pre(() => ...)` in a Svelte rune module.
func SvelteEffectRune(call *ast.Node, checkerAdapter *checker.Checker) (string, bool) {
	if !svelteRuneModule.Test(ast.GetSourceFileOfNode(call).FileName()) {
		return "", false
	}
	callee := callsyntax.SkipOuterExpressions(call.Expression())
	rune := callee
	if ast.IsPropertyAccessExpression(callee) {
		rune = callee.Expression()
	}
	name := sourceText(callee)
	// An imported `$effect` is some other package's function, not the compiler rune.
	if !svelteEffectRunes.Has(name) || !ast.IsIdentifier(rune) || importedFrom(rune, checkerAdapter) {
		return "", false
	}
	var declarations []*ast.Node
	if symbol := checkerAdapter.GetSymbolAtLocation(rune); symbol != nil {
		declarations = symbol.Declarations
	}
	// Unresolved when the project has no svelte types, ambient when it does; a local function is not the rune.
	if declarationsAllInDeclarationFiles(declarations) {
		return name, true
	}
	return "", false
}

// `class Panel extends LitElement`: a mixin or a base class from elsewhere is not proven to be Lit.
func IsLitElementClass(classNode *ast.Node, checkerAdapter *checker.Checker) bool {
	var base *ast.Node
	if clauses := classNode.ClassLikeData().HeritageClauses; clauses != nil {
		for _, clause := range clauses.Nodes {
			if clause.AsHeritageClause().Token != ast.KindExtendsKeyword {
				continue
			}
			if types := clause.AsHeritageClause().Types; len(types.Nodes) > 0 {
				base = types.Nodes[0].Expression()
			}
			break
		}
	}
	if base == nil {
		return false
	}
	name, ok := importedHook(base, checkerAdapter, litModules)
	return ok && litBaseClasses.Has(name)
}

// sourceText is `node.getText()`.
func sourceText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

// importedFrom is `importedFrom(identifier, checker)` of security/bindings.ts read as a truthy value.
func importedFrom(identifier *ast.Node, checkerAdapter *checker.Checker) bool {
	return securitybindings.ImportedFrom(identifier, checkerAdapter) != nil
}
