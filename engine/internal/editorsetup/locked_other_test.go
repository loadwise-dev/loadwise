//go:build !windows

package editorsetup

import (
	"os"
	"path/filepath"
	"testing"
)

// unusableLauncher turns the trae launcher of bin into a link loop and adds an nvim that cannot be executed.
func unusableLauncher(t *testing.T, _ *sandbox, bin string) func() {
	t.Helper()
	launcher := filepath.Join(bin, "trae")
	if err := os.Remove(launcher); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(launcher, launcher); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "nvim"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return func() {}
}
