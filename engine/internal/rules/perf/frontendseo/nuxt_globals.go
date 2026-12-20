// Port of lib/performance/frontend/seo/nuxt-globals.ts.
package frontendseo

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Nuxt auto-imports its composables and declares $fetch globally. The declarations live in the
// generated .nuxt folder, which is usually not checked in, so an unresolved name is read as Nuxt's own.
var nuxtModules = []string{"#imports", "#app", "nuxt/app"}

// Whether expression is Nuxt's name: imported from Nuxt, or a global only declaration files declare.
func isNuxtGlobal(expression *ast.Node, typeChecker *checker.Checker, name string) bool {
	target := ast.SkipOuterExpressions(tsx.Unreparse(expression), ast.OEKAll)
	if !ast.IsIdentifier(target) {
		return false
	}
	if imported, ok := collections.ImportedName(target, typeChecker, nuxtModules); ok && imported == name {
		return true
	}
	if target.Text() != name {
		return false
	}
	if symbol := typeChecker.GetSymbolAtLocation(target); symbol != nil {
		for _, declaration := range symbol.Declarations {
			if !ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
				return false
			}
		}
	}
	return true
}
