package editorsetup

import (
	"os"
	"path/filepath"
	"testing"
)

// unusableLauncher empties the trae launcher of bin, which setup treats like one it cannot read. Opening it without
// sharing would be closer to a locked file, but GitHub's Windows machines read such a file anyway.
func unusableLauncher(t *testing.T, _ *sandbox, bin string) func() {
	t.Helper()
	if err := os.WriteFile(filepath.Join(bin, "trae.cmd"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return func() {}
}
