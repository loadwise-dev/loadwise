// Package rel ports the reliability site-fix builders under lib/reliability/site-fixes/ (except unreachable-code, which
// lives in package source, and error-rethrown-without-cause / throw-non-error, which depend on in-process symbol-keyed
// plans attached by the JS checker).
package rel

import "github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"

// Builders returns the reliability site-fix builders ported by this package.
func Builders() sitefix.Registry {
	return sitefix.Registry{
		"assignment-in-condition":         assignmentFix,
		"nan-comparison":                  nanFix,
		"invalid-typeof-comparison":       typeofFix,
		"loop-index-past-length":          loopBoundFix,
		"unguarded-boundary-access":       optionalAccessFix,
		"crlf-unsafe-line-split":          crlfSplitFix,
		"file-handle-not-closed":          wrapInFinally,
		"query-runner-not-released":       wrapInFinally,
		"browser-not-closed":              wrapInFinally,
		"pool-without-connection-timeout": poolTimeoutFix,
	}
}
