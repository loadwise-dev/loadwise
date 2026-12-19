// Port of lib/performance/query-loops/package-declarations.ts.
package queryloopstransaction

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
)

// DeclarationOf is declarationOf of package-declarations.ts (nil when undefined). The declaration a call resolves to,
// and the package its module path belongs to.
func DeclarationOf(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	signature := typeChecker.GetResolvedSignature(call)
	if signature == nil {
		return nil
	}
	return signature.Declaration()
}

// IsInPackages is isInPackages of package-declarations.ts.
func IsInPackages(declaration *ast.Node, packages []string) bool {
	if declaration == nil {
		return false
	}
	modulePath, ok := coresyntaxast.ModulePathOf(declaration)
	// `!!modulePath`: an empty path is falsy.
	if !ok || modulePath == "" {
		return false
	}
	for _, name := range packages {
		if strings.HasPrefix(modulePath, name) {
			return true
		}
	}
	return false
}
