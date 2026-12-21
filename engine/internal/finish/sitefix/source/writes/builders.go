// Package writes ports the performance write-shape site-fix builders: writes.ts, last-insert-id.ts,
// delete-preflight.ts, guard-queries.ts, and prisma-aggregates.ts.
package writes

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
)

// Builders returns the site-fix builders ported by this package.
func Builders() sitefix.Registry {
	schemas := &projectSchemas{}
	return sitefix.Registry{
		"prisma-read-modify-write":  prismaReadModifyWriteFix,
		"pg-dynamic-query-text":     pgDynamicQueryTextFix,
		"prisma-dependent-writes":   prismaDependentWritesFix,
		"drizzle-last-insert-id":    insertResultFix,
		"drizzle-write-preflight":   deletePreflight,
		"guard-query-per-request":   guardQueryWrappedFix,
		"prisma-distinct-in-memory": prismaDistinctFix,
		"prisma-relation-count-in-list": fixkit.RequireReview(
			"Counts are read in separate queries, outside any batch transaction, so they can disagree with the page.",
			func(input sitefix.Input) *sitefix.Result { return relationCountFix(input, schemas) },
			nil,
		),
	}
}
