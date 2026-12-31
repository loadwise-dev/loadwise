package system_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

func TestBoundedReadFollowsAFileLink(t *testing.T) {
	directory := t.TempDir()
	file := filepath.Join(directory, "real.vue")
	if err := os.WriteFile(file, []byte("<script>const page = 1;</script>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(directory, "linked.vue")
	if err := os.Symlink(file, link); err != nil {
		t.Skip("this machine does not allow creating a file link")
	}
	text, err := system.ReadBoundedSource(osvfs.FS(), tspath.NormalizeSlashes(link), "Vue")
	if err != nil || text != "<script>const page = 1;</script>\n" {
		t.Errorf("%q %v", text, err)
	}
}

func TestBoundedReadRefusesAFolderLink(t *testing.T) {
	directory := t.TempDir()
	folder := filepath.Join(directory, "folder")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(directory, "folder-link")
	if runtime.GOOS == "windows" {
		// A junction needs no privilege, which a Windows symbolic link does.
		if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, folder).CombinedOutput(); err != nil {
			t.Skipf("this machine does not allow creating a junction: %s", output)
		}
	} else if err := os.Symlink(folder, link); err != nil {
		t.Skip("this machine does not allow creating a directory link")
	}
	_, err := system.ReadBoundedSource(osvfs.FS(), tspath.NormalizeSlashes(link), "Vue")
	if err == nil || err.Error() != "Vue source is not a regular file" {
		t.Errorf("%v", err)
	}
}
