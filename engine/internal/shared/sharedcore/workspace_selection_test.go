package sharedcore

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestRealTargetOfMissingPathKeepsItsNameBelowTheRealParent(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{"/repo/apps/web/package.json": `{}`}, true)
	cases := map[string]string{
		"/repo/apps/web":           "/repo/apps/web",
		"/repo/apps/new":           "/repo/apps/new",
		"/repo/apps/new/deeper/":   "/repo/apps/new/deeper",
		"/repo/missing/inner/x.ts": "/repo/missing/inner/x.ts",
	}
	for filename, want := range cases {
		if got := realTarget(fileSystem, filename); got != want {
			t.Errorf("realTarget(%q) = %q, want %q", filename, got, want)
		}
	}
}
