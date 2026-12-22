// Port of lib/performance/query-loops/package-declarations.ts.
package queryloopstransaction

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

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
