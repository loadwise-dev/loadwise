// Port of lib/performance/scan-inventories.ts.
package perfcore

import (
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormprisma"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/requestnode"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/frontendlifecycle"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/loggerconfig"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relcore"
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
