//go:build !windows

package privatedir

import (
	"os"
	"path/filepath"
	"testing"
)

func realPath(t *testing.T, path string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

func makeFolder(t *testing.T, path string, mode os.FileMode) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	// MkdirAll takes the process's mask off the mode.
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func refused(t *testing.T, directory string, why string) {
	t.Helper()
	if folder, err := Open(directory); err == nil {
		t.Errorf("%s: the folder %s is used", why, folder.Path)
	}
}

func TestANewFolderIsClosedToOtherAccounts(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "loadwise", "cache")
	folder, err := Open(directory)
	if err != nil {
		t.Fatal(err)
	}
	if folder.Path != realPath(t, directory) {
		t.Errorf("the folder is %s, want %s", folder.Path, realPath(t, directory))
	}
	for _, made := range []string{directory, filepath.Dir(directory)} {
		info, err := os.Stat(made)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != ownerOnly {
			t.Errorf("%s was made with mode %o", made, info.Mode().Perm())
		}
	}
}

func TestAnExistingFolderOnlyTheUserCanWriteIsKept(t *testing.T) {
	directory := makeFolder(t, filepath.Join(t.TempDir(), "cache"), 0o755)
	folder, err := Open(directory)
	if err != nil {
		t.Fatal(err)
	}
	if folder.Path != realPath(t, directory) {
		t.Errorf("the folder is %s, want %s", folder.Path, directory)
	}
	if info, err := os.Stat(directory); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("the mode of the folder that was there was changed (%v)", err)
	}
}

func TestAFolderOthersCanWriteIsNotUsed(t *testing.T) {
	base := t.TempDir()
	refused(t, makeFolder(t, filepath.Join(base, "all"), 0o777), "everyone may write")
	refused(t, makeFolder(t, filepath.Join(base, "group"), 0o775), "the group may write")
	refused(t, makeFolder(t, filepath.Join(base, "sticky"), 0o777|os.ModeSticky), "everyone may write, sticky")
	refused(t, filepath.Join("cache", "loadwise"), "a relative path")
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	refused(t, file, "a file")
}

func TestAFolderOnTheWayThatOthersCanWriteIsNotPassed(t *testing.T) {
	base := t.TempDir()
	open := makeFolder(t, filepath.Join(base, "open"), 0o777)
	refused(t, filepath.Join(open, "loadwise", "cache"), "a folder above is open to all")
	if _, err := os.Stat(filepath.Join(open, "loadwise")); err == nil {
		t.Error("a folder was made below one that others can write")
	}
	// Others can add names to a sticky folder but cannot replace the user's.
	sticky := makeFolder(t, filepath.Join(base, "sticky"), 0o777|os.ModeSticky)
	if _, err := Open(filepath.Join(sticky, "loadwise", "cache")); err != nil {
		t.Errorf("a sticky folder above: %v", err)
	}
}

func TestALinkTheUserMadeLeadsToTheRealFolder(t *testing.T) {
	base := t.TempDir()
	target := makeFolder(t, filepath.Join(base, "disk", "cache"), 0o700)
	link := filepath.Join(base, "cache")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	folder, err := Open(filepath.Join(link, "loadwise"))
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(realPath(t, target), "loadwise"); folder.Path != want {
		t.Errorf("the folder is %s, want %s", folder.Path, want)
	}
	makeFolder(t, filepath.Join(base, "disk"), 0o777)
	refused(t, filepath.Join(link, "loadwise"), "the link leads below a folder that is open to all")
	refused(t, filepath.Join(link, "fresh", "cache"), "the missing folder is below the same open ancestor")
	if _, err := os.Lstat(filepath.Join(target, "fresh")); !os.IsNotExist(err) {
		t.Errorf("expected no folder to be created through the link, got %v", err)
	}
}

// Another account's folders and links need the right to give files away.
func TestAnotherAccountsFolderOrLinkIsNotUsed(t *testing.T) {
	if os.Getuid() != rootUser {
		t.Skip("only the superuser can make a file another account owns")
	}
	const other = 12345
	// The superuser's own temporary folder may lie below one that is closed to everyone else.
	base := makeFolder(t, filepath.Join(t.TempDir(), "base"), 0o755)
	theirs := makeFolder(t, filepath.Join(base, "theirs"), 0o755)
	if err := os.Chown(theirs, other, other); err != nil {
		t.Fatal(err)
	}
	refused(t, theirs, "another account owns the folder")
	refused(t, filepath.Join(theirs, "cache"), "another account owns the folder above")
	shared := makeFolder(t, filepath.Join(base, "shared"), 0o777|os.ModeSticky)
	planted := filepath.Join(shared, "cache")
	if err := os.Symlink(makeFolder(t, filepath.Join(base, "private"), 0o700), planted); err != nil {
		t.Fatal(err)
	}
	if err := os.Lchown(planted, other, other); err != nil {
		t.Fatal(err)
	}
	refused(t, filepath.Join(planted, "loadwise"), "another account made the link")
	if listed, err := os.ReadDir(filepath.Join(base, "private")); err != nil || len(listed) != 0 {
		t.Errorf("the folder the link leads to holds %v (%v)", listed, err)
	}
}
