package system

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A PATH folder outside the project can be a junction into it, which only a native realpath shows. The test stands in
// for the junction it may not be able to create.
func TestGitExecutableFollowsItsRealPathIntoTheProject(t *testing.T) {
	name := "git"
	if runtime.GOOS == "windows" {
		name = "git.exe"
	}
	outside, project := t.TempDir(), t.TempDir()
	candidate, planted := filepath.Join(outside, name), filepath.Join(project, name)
	for _, file := range []string{candidate, planted} {
		if err := os.WriteFile(file, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", outside)
	original := realpath
	t.Cleanup(func() { realpath = original })
	realpath = func(path string) (string, error) {
		if path == candidate {
			return original(planted)
		}
		return original(path)
	}
	if executable := gitExecutable(project); executable != "" {
		t.Errorf("gitExecutable trusted %q, which resolves into the project", executable)
	}
}
