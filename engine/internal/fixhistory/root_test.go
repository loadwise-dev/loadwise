package fixhistory

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestProjectRootStopsAtTheWorkTreeAndHome(t *testing.T) {
	outer, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, directory := range []string{"repository/.git", "repository/src", "project/src"} {
		if err := os.MkdirAll(filepath.Join(outer, filepath.FromSlash(directory)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"package.json", "project/tsconfig.json"} {
		if err := os.WriteFile(filepath.Join(outer, filepath.FromSlash(file)), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// HOME names the home folder through a link, as a Windows 8.3 short name or a linked home folder would.
	home := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(outer, home); err != nil {
		if output, err := exec.Command("cmd", "/c", "mklink", "/J", home, outer).CombinedOutput(); err != nil {
			t.Skip(string(output))
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for start, want := range map[string]string{"repository/src": "repository", "project/src": "project", ".": "."} {
		if got := FindProjectRoot(filepath.Join(outer, filepath.FromSlash(start))); got != filepath.Join(outer, want) {
			t.Error(start, got)
		}
	}
}
