package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestSharedListingsAnswerAsTheDiskDoes(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a/one.html", "a/b/two.html", "three.ts"} {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Symlink(filepath.Join(root, "a"), filepath.Join(root, "link"))
	answers := func(session *Session) string {
		fileSystem, result := session.FS(), ""
		for _, name := range []string{"", "a", "a/b", "A", "link", "link/one.html", "a/one.html", "a/b/two.html", "a/none", "none/none", "three.ts"} {
			path := tspath.CombinePaths(tspath.NormalizeSlashes(root), name)
			result += fmt.Sprintln(name, fileSystem.DirectoryExists(path), fileSystem.FileExists(path), fileSystem.Realpath(path),
				fileSystem.GetAccessibleEntries(path))
		}
		return result
	}
	alone, sharing := NewSession(), NewSession()
	directories := files.NewDirectories()
	for _, folder := range []string{root, filepath.Join(root, "a"), filepath.Join(root, "a", "b")} {
		directories.Read(folder)
	}
	sharing.ShareDirectories(directories)
	if want, got := answers(alone), answers(sharing); got != want {
		t.Errorf("shared:\n%s\nfrom the disk:\n%s", got, want)
	}
}
