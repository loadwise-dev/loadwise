package filesnginx

import "testing"

func TestIsPackageManifestReadsTheLastSegmentOfEitherSeparator(t *testing.T) {
	for file, want := range map[string]bool{
		"package.json":           true,
		"/repo/package.json":     true,
		`C:\repo\package.json`:   true,
		"/repo/old-package.json": false,
		"/repo/package.json/":    false,
		"":                       false,
	} {
		if got := IsPackageManifest(file); got != want {
			t.Errorf("%q: %v", file, got)
		}
	}
}
