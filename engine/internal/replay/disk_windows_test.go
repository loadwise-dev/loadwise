package replay

import "testing"

// Windows finds a device under these names in every folder, so a listing cannot say that nothing is there.
func TestANameWindowsKeepsForADeviceIsNotTakenForMissing(t *testing.T) {
	for _, name := range []string{"nul", "aux.ts", "COM1.js", "con .txt", "a*b", "ünïcode"} {
		if plainName(name) {
			t.Errorf("%s counts as a plain name, want it left to Windows", name)
		}
	}
	for _, name := range []string{"app.ts", "console.js", "com.ts", "My File (1).txt", "PROGRA~1"} {
		if !plainName(name) {
			t.Errorf("%s does not count as a plain name", name)
		}
	}
}
