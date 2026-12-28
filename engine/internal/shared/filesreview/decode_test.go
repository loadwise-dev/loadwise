package filesreview

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// Node writes one U+FFFD for each cut-off character and each bad byte.
func TestReadTextDecodesAsNode(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(file, []byte("a\xf0\x9f\x98b\xe2\x82\xff\xffc"), 0o600); err != nil {
		t.Fatal(err)
	}
	text := readText(osvfs.FS(), filepath.ToSlash(file))
	if want := "a\uFFFDb\uFFFD\uFFFD\uFFFDc"; text == nil || *text != want {
		t.Errorf("read %v, want %q", text, want)
	}
}
