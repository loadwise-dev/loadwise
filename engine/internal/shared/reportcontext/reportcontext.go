// Package reportcontext holds what the performance and reliability analyzers' report functions attach to a finding: the
// reviewed-in-source reason, the contextual reason, the hot-path rank and the loop impact.
package reportcontext

func IsVendoredMinified(file string) bool {
	return isVendoredMinified(file)
}
