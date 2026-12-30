// Package shapes holds the performance query-shape and index site-fix builders, among them orm-cartesian-include,
// redis-incr-then-expire and retry-without-backoff, plus Redis keys, queue loops and transaction I/O.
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
		"mongoose-missing-lean":        mongooseLeanFix,
	}
}
