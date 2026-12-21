// Package syncio ports performance/site-fixes/sync-calls.ts, sync-imports.ts, streams.ts,
// backend-mastery-fixes.ts, and shared/fix/import-text-edits.ts (newImportInsertion).
package syncio

import "github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"

// Builders returns the site-fix builders for sync I/O, streams, and Express/HTTP loop rules.
func Builders() sitefix.Registry {
	plans := &importPlans{}
	return sitefix.Registry{
		"node-sync-fs-in-async":          reviewConcurrency(fixWithImports(plans, fsRewrite), concurrencyReview),
		"node-sync-compression-in-async": reviewConcurrency(fixWithImports(plans, compressionRewrite), concurrencyReview),
		"node-sync-crypto-in-async":      reviewConcurrency(fixWithImports(plans, cryptoRewrite), concurrencyReview),
		"node-sync-process-in-async": fixkitRequireReview(
			"The child process no longer shares the parent stdio and its failure surfaces as a rejection.",
			fixWithImports(plans, childProcessRewrite),
		),
		"password-hash-sync-in-async": reviewConcurrency(
			fixBcrypt,
			"The hashes in the map callback now run concurrently, so their order and error timing change.",
		),
		"stream-pipe-unhandled-error": pipelineFix,
		"request-number-unvalidated":  numberGuardFix,
		"sequential-http-in-loop": fixkitRequireReview(
			"Confirm the requests are independent, their results are not collected in loop order, and the API tolerates concurrent calls.",
			sequentialHttpFix,
		),
		"express-missing-compression": fixkitRequireReview(
			"Ensure `compression` is installed (`npm i compression`) and not duplicated behind a compressing reverse proxy.",
			expressMissingCompressionFix,
		),
	}
}
