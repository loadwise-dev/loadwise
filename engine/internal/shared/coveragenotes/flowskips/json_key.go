package flowskips

import "github.com/loadwise-dev/loadwise/engine/internal/jskit"

// jsonKey is JSON.stringify of an array of strings, the key of a note.
func jsonKey(parts ...string) string {
	return jskit.JSONStringify(parts)
}
