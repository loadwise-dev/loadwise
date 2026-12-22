package perfanalysis

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// Many swept folders share one listing, which must select the same files as listing each folder.
func TestSourceSweepFilesSharesOneListing(t *testing.T) {
	t.Cleanup(scanservice.EnableGit())
	repository := t.TempDir()
	if output, err := exec.Command("git", "init", "-q", repository).CombinedOutput(); err != nil {
		t.Skipf("git: %v %s", err, output)
	}
	write := func(name, text string) {
		t.Helper()
		filename := filepath.Join(repository, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(filename), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitignore", "ignored.ts\n")
	roots := jskit.NewSet[string]()
	for index := range sharedListingRoots + 1 {
		folder := fmt.Sprintf("packages/p%d/src", index)
		write(folder+"/index.ts", "")
		write(folder+"/nested/deep.ts", "")
		write(folder+"/ignored.ts", "")
		roots.Add(filepath.Join(repository, filepath.FromSlash(folder)))
	}
	fileSystem := osvfs.FS()
	filesIn := SourceSweepFiles(fileSystem, jskit.NewMap[string, *LeftOutScope](), roots)
	for _, folder := range roots.Values() {
		shared, alone := filesIn(folder), listFiles(fileSystem, folder)
		if len(shared) != 2 || !slices.Equal(shared, alone) {
			t.Errorf("%s: shared %v, alone %v", folder, shared, alone)
		}
	}
}

func TestCommonFolder(t *testing.T) {
	root := t.TempDir()
	for want, folders := range map[string][]string{
		root:                      {filepath.Join(root, "a", "b"), filepath.Join(root, "ab")},
		filepath.Join(root, "a"):  {filepath.Join(root, "a"), filepath.Join(root, "a", "b")},
		filepath.Join(root, "ab"): {filepath.Join(root, "ab", "c"), filepath.Join(root, "ab", "d")},
	} {
		if got := commonFolder(folders); got != want {
			t.Errorf("%v: got %s, want %s", folders, got, want)
		}
	}
}
