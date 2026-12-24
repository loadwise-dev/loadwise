// Package jsxruntime tells whether a file's JSX provably compiles to something other than React.
package jsxruntime

import (
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

// Packages that bring a reconciler with React's key and component identity rules: a component type that is new on each
// render is mounted again, and items without a key are matched by position. A project that wraps one of them (an
// Emotion or Ink style factory) has to declare it too.
var reactLikePackages = []string{"react", "react-dom", "react-native", "preact", "vue", "inferno"}

// A version range of the registry. A workspace, a folder and an alias are written differently, and npm workspaces use
// `*`; the package behind any of them may wrap React.
var registryRange = regexp.MustCompile(`^(?:catalog:|[\^~<>=v\s]*\d)`)

// ForeignReason explains why React's claims do not hold for this file, or returns "" without positive proof.
// The proof is that JSX is configured to come from a declared package while no manifest above the file
// declares React or a React-compatible renderer, so that package cannot be a wrapper around one.
func ForeignReason(context *rule.Context, project string) string {
	module := configuredModule(context, project)
	packageName := packageNameOf(module)
	// hono/jsx/dom is a hooks-based client renderer that follows React's identity rules.
	if packageName == "" || slices.Contains(reactLikePackages, packageName) || module == "hono/jsx/dom" {
		return ""
	}
	if importsReactByPath(context.File) || !declaresOnlyForeign(context, packageName) {
		return ""
	}
	return "This file's JSX comes from `" + packageName + "` and the project does not depend on React, so React's reconciliation does not apply."
}

// configuredModule is the module the compiler takes this file's JSX from: the automatic runtime's import source,
// or else the import behind the classic factory named by a pragma or tsconfig.
func configuredModule(context *rule.Context, project string) string {
	options := core.CompilerOptions{}
	if context.Program != nil && context.Program.Options != nil {
		configured := context.Program.Options
		options.Jsx, options.JsxFactory, options.JsxImportSource = configured.Jsx, configured.JsxFactory, configured.JsxImportSource
	}
	if project != "" {
		options.JsxImportSource = project
	}
	file := context.File
	if runtime := ast.GetJSXImplicitImportBase(&options, file); runtime != "" {
		return runtime
	}
	factory := ast.GetPragmaArgument(ast.GetPragmaFromSourceFile(file, "jsx"), "factory")
	if factory == "" && options.Jsx == core.JsxEmitReact {
		factory = options.JsxFactory
	}
	if factory == "" || context.Checker == nil {
		return ""
	}
	root, _, _ := strings.Cut(factory, ".")
	// A binding called React is React's namespace, often re-exported by a host platform.
	if root == "React" {
		return ""
	}
	binding := context.Checker.ResolveName(root, file.AsNode(), ast.SymbolFlagsValue|ast.SymbolFlagsAlias, true)
	if binding == nil || len(binding.Declarations) != 1 {
		return ""
	}
	return importedModule(binding.Declarations[0])
}

// importedModule returns the specifier of the import that declares a value binding.
func importedModule(declaration *ast.Node) string {
	if !ast.IsImportSpecifier(declaration) && !ast.IsImportClause(declaration) && !ast.IsNamespaceImport(declaration) {
		return ""
	}
	if ast.IsTypeOnlyImportDeclaration(declaration) {
		return ""
	}
	for node := declaration; node != nil; node = node.Parent {
		if ast.IsImportDeclaration(node) && ast.IsStringLiteral(node.ModuleSpecifier()) {
			return node.ModuleSpecifier().Text()
		}
	}
	return ""
}

// importsReactByPath catches platforms that re-export React under their own package, such as
// `@host/core/shared/react`, which no manifest entry shows.
func importsReactByPath(file *ast.SourceFile) bool {
	return slices.ContainsFunc(file.Imports(), func(specifier *ast.Node) bool {
		return slices.ContainsFunc(strings.Split(specifier.Text(), "/"), func(segment string) bool {
			return slices.Contains(reactLikePackages, segment)
		})
	})
}

// packageNameOf returns the package of a bare specifier, or "" for a path or subpath import.
func packageNameOf(module string) string {
	if module == "" || strings.HasPrefix(module, ".") || strings.HasPrefix(module, "/") || strings.HasPrefix(module, "#") {
		return ""
	}
	parts := strings.SplitN(module, "/", 3)
	if strings.HasPrefix(module, "@") {
		if len(parts) < 2 {
			return ""
		}
		return parts[0] + "/" + parts[1]
	}
	return parts[0]
}

// declaresOnlyForeign reports that an ancestor manifest installs the package from a registry (which rules out path
// aliases and workspace wrappers) and that none declares a React-like package.
func declaresOnlyForeign(context *rule.Context, packageName string) bool {
	installed := false
	reactLike := secexposure.NearestManifestAnswer(context.FS(), context.File.FileName(), func(manifest secexposure.Manifest, _ string) (bool, bool) {
		for _, name := range reactLikePackages {
			if _, declared := secexposure.DeclaredRange(manifest, name); declared {
				return true, true
			}
		}
		if declaredRange, declared := secexposure.DeclaredRange(manifest, packageName); declared {
			installed = installed || registryRange.MatchString(declaredRange)
		}
		return false, false
	})
	return installed && !reactLike
}
