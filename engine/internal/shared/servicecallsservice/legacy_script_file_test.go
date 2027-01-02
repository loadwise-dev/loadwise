package servicecallsservice

import "testing"

func TestLegacyScriptFile(t *testing.T) {
	for name, want := range map[string]bool{
		"app/main.js":          true,
		"app/main.CjS":         true,
		"app/main.mJS":         true,
		".js":                  true,
		"app/main.d.ts":        false,
		"app/main.jsx":         false,
		"app/main.js.map":      false,
		"app/main.ts":          false,
		"app.js/main":          false,
		"app/mainjs":           false,
		"app/main.js\n":        false,
		"app/main.js/entry.ts": false,
	} {
		if got := legacyScriptFile(name); got != want {
			t.Errorf("legacyScriptFile(%q) = %t, want %t", name, got, want)
		}
	}
}
