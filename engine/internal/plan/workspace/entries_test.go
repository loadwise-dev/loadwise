package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFolderInputOfTheRootConfigLeavesOutOtherPackages(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "tsconfig.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	planner := newPlanner(root, Options{})
	ownership := &Ownership{
		RootConfig:     fileKey(filepath.Join(root, "tsconfig.json")),
		RootExclusions: map[string]bool{"packages/web": true},
	}
	entries := planner.workspaceEntries([]string{"."}, ownership)
	if len(entries) != 1 || !entries[0].ExcludedRoots["packages/web"] {
		t.Fatalf("entries = %+v", entries)
	}
}
