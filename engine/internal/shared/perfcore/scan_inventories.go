// Port of lib/performance/scan-inventories.ts.
package perfcore

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/loggerconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
)

// WithSourceScanInventories runs `scan` inside every inventory scope a source scan needs.
// withSchemaInventory sits between the next-env and Prisma scopes in the TypeScript. The Go schema inventory belongs to
// the `*rule.Program` and is created on first use (schema.SchemaInventory), so no scope is opened here.
func WithSourceScanInventories[Result any](scan func() Result) Result {
	return relcore.WithManifestInventory(func() Result {
		return loggerconfig.WithNextEnvInventory(func() Result {
			return ormprisma.WithPrismaPackageInventory(func() Result {
				return frontendlifecycle.WithSeoPackageInventory(func() Result {
					return requestnode.WithSiblingConfigInventory(func() Result {
						return requestnode.WithReviewPaths(scan)
					})
				})
			})
		}, nil)
	})
}
