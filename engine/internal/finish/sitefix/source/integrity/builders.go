// Package integrity ports the performance datastore integrity and guard site-fix builders: integrity.ts
// (pg-unreleased-checkout, pool-created-per-request-or-item, prisma-transaction-client-escape, prisma-scope-unverified),
// integrity-drizzle.ts (drizzle-scope-unverified, drizzle-unfiltered-write), json-parse.ts,
// await-before-early-exit.ts, and workbook-decodes.ts.
package integrity

import "github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"

// Builders returns the site-fix builders ported by this package.
func Builders() sitefix.Registry {
	return sitefix.Registry{
		"pg-unreleased-checkout":           unreleasedCheckout,
		"pool-created-per-request-or-item": poolPerRequestWrapped,
		"prisma-transaction-client-escape": transactionClientEscapeWrapped,
		"prisma-scope-unverified":          prismaScopeUnverifiedWrapped,
		"drizzle-scope-unverified":         drizzleScopeUnverifiedWrapped,
		"drizzle-unfiltered-write":         drizzleUnfilteredWrite,
		"json-parse-unguarded":             answerBadRequestWrapped,
		"await-before-early-exit":          awaitBeforeEarlyExitWrapped,
		"repeated-workbook-decode":         shareWorkbook,
	}
}
