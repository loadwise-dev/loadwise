package system

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestGitExecutableReusesAlternatingDirectories(t *testing.T) {
	bin, root, subdir := t.TempDir(), t.TempDir(), t.TempDir()
	name := "git"
	if runtime.GOOS == "windows" {
		name = "git.exe"
	}
	candidate := filepath.Join(bin, name)
	t.Setenv("PATH", bin)
	if GitExecutable(root) != "" {
		t.Fatal("expected a miss before git exists")
	}
	if err := os.WriteFile(candidate, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	original := realpath
	t.Cleanup(func() { realpath = original })
	lookups := 0
	realpath = func(path string) (string, error) {
		if path == candidate {
			lookups++
		}
		return original(path)
	}
	for _, directory := range []string{root, subdir, root, subdir} {
		if GitExecutable(directory) == "" {
			t.Fatalf("no git for %s", directory)
		}
	}
	if lookups != 2 {
		t.Errorf("git resolved %d times, want once per directory", lookups)
	}
	t.Setenv("PATH", t.TempDir())
	if GitExecutable(root) != "" {
		t.Error("reused an executable after PATH changed")
	}
}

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
	if executable := GitExecutable(project); executable != "" {
		t.Errorf("gitExecutable trusted %q, which resolves into the project", executable)
	}
}
