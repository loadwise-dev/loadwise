// Package shapes ports the performance query-shape and index site-fix builders: indexes.ts, drizzle-index.ts,
// query-shapes.ts (orm-cartesian-include, redis-incr-then-expire, retry-without-backoff), redis-keys.ts,
// queue-loops.ts, and transaction-io.ts.
package shapes

import "github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"

// Builders returns the site-fix builders ported by this package.
func Builders() sitefix.Registry {
	folders := &migrationFolders{}
	fromDeclaration := func(input sitefix.Input) *sitefix.Result { return fixFromDeclaration(input, folders) }
	return sitefix.Registry{
		"index-missing-filter":         fromDeclaration,
		"index-missing-order":          fromDeclaration,
		"index-unusable-pattern":       fromDeclaration,
		"index-unusable-expression":    fromDeclaration,
		"index-missing-foreign-key":    func(input sitefix.Input) *sitefix.Result { return fixForeignKey(input, folders) },
		"orm-cartesian-include":        cartesianIncludeFix,
		"redis-incr-then-expire":       incrThenExpireFix,
		"retry-without-backoff":        retryBackoffFix,
		"redis-keys-command":           redisKeysFix,
		"queue-add-in-loop":            queueAddWrappedFix,
		"external-call-in-transaction": moveExternalCall,
	}
}
