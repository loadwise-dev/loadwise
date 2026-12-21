// Package queryloops ports performance/site-fixes/query-loops.ts, query-loop-*.ts, and batch-loops.ts.
package queryloops

import "github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"

// Builders returns the site-fix builders for loop-query and materialization rules.
func Builders() sitefix.Registry {
	return sitefix.Registry{
		"prisma-query-in-loop":          prismaQueryInLoop,
		"pg-query-in-loop":              pgQueryInLoop,
		"redis-command-in-loop":         redisCommandInLoop,
		"prisma-count-materialization":  prismaCountMaterialization,
		"prisma-first-materialization":  prismaFirstMaterialization,
		"prisma-filter-materialization": prismaFilterMaterialization,
		"prisma-top-k-materialization":  prismaTopKMaterialization,
		"pg-first-materialization":      pgFirstMaterialization,
		"pg-count-materialization":      pgCountMaterialization,
		"drizzle-query-in-loop":         drizzleQueryInLoop,
		"orm-query-in-loop":             ormQueryInLoop,
		"notification-send-in-loop":     notificationSendInLoop,
	}
}
