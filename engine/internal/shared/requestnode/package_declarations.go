// Port of lib/performance/datastores/package-declarations.ts.
package requestnode

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// PG_PACKAGES: the pg driver and the typings that declare its classes.
var PG_PACKAGES = []string{"pg", "@types/pg", "pg-pool", "@types/pg-pool"}

const nodeModulesMarker = "/node_modules/"

// DeclaringPackageFolder is declaringPackageFolder: the package folder (`.../node_modules/ioredis`) a declaration's
// file sits in, when that package is one of `packages`. The last `node_modules` segment names the package, so a nested
// copy counts. ok is false where TypeScript returns undefined.
func DeclaringPackageFolder(declaration *ast.Node, packages []string) (folder string, ok bool) {
	filename := system.NormalizeSlashes(ast.GetSourceFileOfNode(declaration).FileName())
	start := strings.LastIndex(filename, nodeModulesMarker)
	if start < 0 {
		return "", false
	}
	packageStart := start + len(nodeModulesMarker)
	for _, candidate := range packages {
		if strings.HasPrefix(filename[packageStart:], candidate+"/") {
			return filename[:packageStart] + candidate, true
		}
	}
	return "", false
}
