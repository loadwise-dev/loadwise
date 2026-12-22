package corerules

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestNextAppRouteIsFoundThroughALinkedCheckout(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]any{
		"/project/package.json":   `{"dependencies":{"next":"15"}}`,
		"/project/app/page.tsx":   "",
		"/project/app/layout.tsx": "",
		"/linked":                 vfstest.Symlink("/project"),
	}, true)
	if !isNextAppRoute(fileSystem, "/linked/app/page.tsx") {
		t.Error("the linked page is not an app route")
	}
	if isNextAppRoute(fileSystem, "/linked/app/layout.tsx") {
		t.Error("a layout is not an app route")
	}
}
