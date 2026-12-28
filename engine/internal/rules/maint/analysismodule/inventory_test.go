package analysismodule

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestScanInventoryUsesTheClientListingOnlyWhenItReportsLinks(test *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{
		"/repo/listed.ts": "export const listed = 1",
		"/repo/added.ts":  "export const added = 2",
	}, true)
	listed := []string{"listed.ts"}
	skippedLink := true
	coverage := &system.InventoryCoverage{SkippedFiles: &[]model.SkippedFile{}}
	host := ScanHost{WithoutGit: true, Inventory: listed, InventorySkippedLink: &skippedLink}
	inventory, err := host.scanInventory(fileSystem, "/repo", model.MaintainabilityPolicy{}, coverage)
	if err != nil || !slices.Equal(inventory, listed) || !coverage.SkippedLink {
		test.Fatalf("client listing = %v, %v, skipped link %v", inventory, err, coverage.SkippedLink)
	}

	host.InventorySkippedLink = nil
	if _, err := host.scanInventory(fileSystem, "/repo", model.MaintainabilityPolicy{}, coverage); err == nil {
		test.Fatal("an older client's listing was not checked against the tree")
	}
}
