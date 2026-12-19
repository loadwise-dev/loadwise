// Port of lib/shared/system/compare-text.ts.
package system

import "github.com/microsoft/typescript-go/loadwise/internal/jskit"

// CompareText is code-unit order: localeCompare depends on the machine's locale and ICU data, so two machines would
// sort the same names differently.
func CompareText(left string, right string) int {
	if left == right {
		return 0
	}
	if jskit.CompareStrings(left, right) < 0 {
		return -1
	}
	return 1
}
