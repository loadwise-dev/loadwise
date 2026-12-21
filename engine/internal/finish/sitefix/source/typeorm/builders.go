// Package typeorm ports performance/site-fixes/typeorm.ts, typeorm-updates.ts, small-rewrites.ts,
// and list-queries.ts.
package typeorm

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
)

// Builders returns the site-fix builders for TypeORM, list-query, and small-rewrite rules.
func Builders() sitefix.Registry {
	return sitefix.Registry{
		"typeorm-existence-materialization": existenceFix,
		"typeorm-wide-projection": fixkit.RequireReview(
			"Entities load only the selected columns, so code that reads another column sees undefined.",
			projectionFix,
			nil,
		),
		"orm-count-materialization": countFix,
		"typeorm-load-then-save": fixkit.RequireReview(
			"update() skips entity hooks, subscribers and cascades that load-then-save ran.",
			loadThenSaveFix,
			nil,
		),
		"json-roundtrip-clone": jsonCloneFix,
		"return-in-finally": fixkit.RequireReview(
			"Errors that the finally block used to swallow now reach the caller.",
			returnInFinallyFix,
			nil,
		),
		"return-newline":             returnNewlineFix,
		"prisma-count-for-existence": countExistenceFix,
		"typeorm-unused-count":       unusedCountFix,
		"unbounded-list-query": fixkit.RequireReview(
			capNote,
			unboundedListFix,
			nil,
		),
		"list-query-overfetch": overfetchOmitFix,
	}
}
