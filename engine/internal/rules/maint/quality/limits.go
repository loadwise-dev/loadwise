// Port of lib/maintainability/quality/limits.ts.
package quality

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// DefaultLimits are the defaults for the size rules; the "maintainability" config section can override each one under
// "limits". Read-only.
var DefaultLimits = model.SizeLimits{LargeModuleLines: 600, LargeClassMembers: 30, LongParameterCount: 5}

// resolvePath is path.resolve(root, file): the file as it is when absolute, otherwise below root.
func resolvePath(root string, file string) string {
	return tspath.ResolvePath(root, file)
}
