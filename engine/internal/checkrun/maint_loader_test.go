package checkrun

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// A fix is computed in byte offsets of UTF-8 text, so a UTF-16 file gets none.
func TestMaintainabilityFixesDoNotReadUTF16Files(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{
		"legacy.ts": "\xff\xfee\x00x\x00p\x00o\x00r\x00t\x00",
		"marked.ts": "\uFEFFexport const value = 1;",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	paths := nodepath.Posix
	if runtime.GOOS == "windows" {
		paths = nodepath.Win32
	}
	loader := newMaintLoader(paths, root, osvfs.FS(), nil)
	if file := loader.Load("legacy.ts"); file != nil {
		t.Errorf("a UTF-16 file was read: %q", file.Text)
	}
	if file := loader.Load("marked.ts"); file == nil || file.Text != "export const value = 1;" {
		t.Errorf("a byte order mark is not dropped: %+v", file)
	}
}
