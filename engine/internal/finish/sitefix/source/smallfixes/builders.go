// Package smallfixes ports the small performance and security site-fix builders: llm-max-tokens, pure-js-hashing,
// upload-limits, page-counts, transaction-escape, template-autoescape, and Dockerfile fixes.
package smallfixes

import "github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"

// Builders returns the site-fix builders ported by this package.
func Builders() sitefix.Registry {
	return sitefix.Registry{
		"llm-call-without-max-tokens":       llmMaxTokensFix,
		"template-autoescape-disabled":      autoescapeFix,
		"typeorm-transaction-client-escape": typeormTxEscapeFix,
		"password-hash-pure-js":             switchToNativeBcrypt,
		"upload-without-size-limit":         uploadLimitFix,
		"dockerfile-add-remote-url":         dockerfileAddRemoteUrlFix,
		"dockerfile-runs-as-root":           dockerfileRunsAsRootFix,
		"count-then-page-serial":            pageCountFix,
	}
}
