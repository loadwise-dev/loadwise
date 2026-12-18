// Package reportcontext holds what the performance and reliability analyzers' report functions attach to a finding:
// the reviewed-in-source reason, the contextual reason, the hot-path rank and the loop impact. Each file is named after
// the TypeScript module it ports (review_context.go is lib/performance/analysis/review-context.ts, and so on) and each
// function names the TypeScript function it mirrors.
package reportcontext

// IsVendoredMinified is isVendoredMinified of lib/shared/analysis/execution-context.ts.
func IsVendoredMinified(file string) bool {
	return isVendoredMinified(file)
}
