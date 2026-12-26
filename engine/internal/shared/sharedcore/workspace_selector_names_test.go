package sharedcore

import "testing"

func TestImplementationSource(t *testing.T) {
	for file, want := range map[string]bool{"a.ts": true, "a.d.ts": false, "a.tsx": true, "a.MJS": true, "a.d.mts": false, "a.json": false, "b.cjs": true} {
		if got := implementationSource.Test(file); got != want {
			t.Errorf("%s: got %v want %v", file, got, want)
		}
	}
}
