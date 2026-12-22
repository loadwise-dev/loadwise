package lwconfig

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// npm and npx put node_modules/.bin on PATH, so a dependency could supply the git a changed-lines check starts.
func TestTheGitOfADependencyIsNeverStarted(t *testing.T) {
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	project := t.TempDir()
	binaries := filepath.Join(project, "node_modules", ".bin")
	if err := os.MkdirAll(binaries, 0o755); err != nil {
		t.Fatal(err)
	}
	name := "git"
	if runtime.GOOS == "windows" {
		name = "git.exe"
	}
	contents, err := os.ReadFile(real)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binaries, name), contents, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binaries)
	if _, err := spawnGit(t.TempDir(), "--version"); err == nil || err.Error() != missingGit {
		t.Fatalf("got %v, want %q", err, missingGit)
	}
}
