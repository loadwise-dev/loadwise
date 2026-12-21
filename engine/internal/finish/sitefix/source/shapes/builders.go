// Package shapes ports the performance query-shape and index site-fix builders: indexes.ts, drizzle-index.ts,
// query-shapes.ts (orm-cartesian-include, redis-incr-then-expire, retry-without-backoff), redis-keys.ts,
// queue-loops.ts, and transaction-io.ts.
package shapes

import "github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"

// Builders returns the site-fix builders ported by this package.
func Builders() sitefix.Registry {
	return sitefix.Registry{
		"index-missing-filter":         fixFromDeclaration,
		"index-missing-order":          fixFromDeclaration,
		"index-unusable-pattern":       fixFromDeclaration,
		"index-unusable-expression":    fixFromDeclaration,
		"index-missing-foreign-key":    fixForeignKey,
		"orm-cartesian-include":        cartesianIncludeFix,
		"redis-incr-then-expire":       incrThenExpireFix,
		"retry-without-backoff":        retryBackoffFix,
		"redis-keys-command":           redisKeysFix,
		"queue-add-in-loop":            queueAddWrappedFix,
		"external-call-in-transaction": moveExternalCall,
	}
}
