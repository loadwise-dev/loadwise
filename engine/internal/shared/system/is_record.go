// Port of lib/shared/system/is-record.ts.
package system

import "github.com/microsoft/typescript-go/loadwise/internal/jskit"

// IsRecord reports whether a decoded JSON value is an object or plain dictionary: not null, not an array. The
// accepted Go shapes are the ones JSON decoding and the engine produce for an object.
func IsRecord(value any) bool {
	switch value.(type) {
	case map[string]any, *jskit.Map[string, any]:
		return true
	}
	return false
}
