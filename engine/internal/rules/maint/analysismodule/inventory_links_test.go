package analysismodule

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// The inventory is what fix previews search, so a link in the project must neither add to it nor hide from it.
func TestLinksLeaveTheScanInventoryAsItIs(t *testing.T) {
	for name, link := range map[string]struct{ at, to string }{
		"a folder outside the root": {"/repo/outside", "/elsewhere"},
		"a dangling folder":         {"/repo/dangling", "/gone"},
		"a file outside the root":   {"/repo/src/shared.ts", "/elsewhere/shared.ts"},
	} {
		list := func(extra map[string]any) []string {
			files := map[string]any{
				"/repo/package.json":   `{"private":true}`,
				"/repo/src/render.ts":  "export const line = 1",
				"/elsewhere/shared.ts": "export const tint = 2",
			}
			for path, entry := range extra {
				files[path] = entry
			}
			coverage := &system.InventoryCoverage{SkippedFiles: &[]model.SkippedFile{}}
			inventory, err := ScanHost{WithoutGit: true}.scanInventory(vfstest.FromMap(files, true), "/repo",
				model.MaintainabilityPolicy{}, coverage)
			if err != nil {
				t.Fatal(err)
			}
			if len(*coverage.SkippedFiles) != 0 {
				t.Errorf("%s: skipped %v", name, *coverage.SkippedFiles)
			}
			return inventory
		}
		unlinked := list(nil)
		linked := list(map[string]any{link.at: vfstest.Symlink(link.to)})
		if !slices.Equal(linked, unlinked) {
			t.Errorf("%s: inventory %v, want %v", name, linked, unlinked)
		}
	}
}
