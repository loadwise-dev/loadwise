package files

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

func writeWalkedTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{"b.ts", "a/one.html", "a/b/two.html", "a.html", ".hidden/x.js", "node_modules/p/i.js", "Z/last.ts", "é/ü.ts"} {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Creating links needs a right that some Windows accounts lack.
	_ = os.Symlink(filepath.Join(root, "a"), filepath.Join(root, "link"))
	_ = os.Symlink(filepath.Join(root, "none"), filepath.Join(root, "broken.html"))
	return root
}

func TestWalkDirVisitsWhatTheDiskHolds(t *testing.T) {
	root := writeWalkedTree(t)
	walks := map[string]func(entry fs.DirEntry) error{
		"whole":     func(fs.DirEntry) error { return nil },
		"skip dir":  skipping("node_modules", fs.SkipDir),
		"skip file": skipping("one.html", fs.SkipDir),
		"stop":      skipping("one.html", fs.SkipAll),
		"fail":      skipping("one.html", fs.ErrInvalid),
	}
	visits := func(walkDir func(string, vfs.WalkDirFunc) error, start string, answer func(fs.DirEntry) error) string {
		result := ""
		err := walkDir(start, func(path string, entry fs.DirEntry, err error) error {
			if entry == nil {
				result += fmt.Sprintln(path, err)
				return err
			}
			result += fmt.Sprintln(path, entry.Name(), entry.Type(), err)
			return answer(entry)
		})
		return result + fmt.Sprint(err)
	}
	for _, start := range []string{root, tspath.NormalizeSlashes(root) + "/", root + "/a/../a", filepath.Join(root, "b.ts"), filepath.Join(root, "link"), filepath.Join(root, "none")} {
		for name, answer := range walks {
			directories := NewDirectories()
			directories.Read(filepath.Join(root, "a"))
			shared := func(path string, walk vfs.WalkDirFunc) error {
				walked, err := directories.WalkDir(path, walk)
				if !walked {
					t.Errorf("%s: not walked", path)
				}
				return err
			}
			if want, got := visits(observed.FS().WalkDir, start, answer), visits(shared, start, answer); got != want {
				t.Errorf("%s from %s:\n%s\nfrom the disk:\n%s", name, start, got, want)
			}
		}
	}
}

func skipping(name string, result error) func(fs.DirEntry) error {
	return func(entry fs.DirEntry) error {
		if entry.Name() == name {
			return result
		}
		return nil
	}
}

func TestWalkDirReadsNoFolderAgain(t *testing.T) {
	root := writeWalkedTree(t)
	directories := NewDirectories()
	folder := filepath.Join(root, "a")
	directories.Read(folder)
	if err := os.WriteFile(filepath.Join(folder, "later.html"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	found := false
	if _, err := directories.WalkDir(root, func(path string, _ fs.DirEntry, _ error) error {
		found = found || filepath.Base(path) == "later.html"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if found {
		t.Error("the walk read a folder that the check had read")
	}
}
