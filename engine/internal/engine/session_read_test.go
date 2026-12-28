package engine

import (
	"os"
	"path/filepath"
	"testing"
)

// Node's UTF-8 decoder replaces a truncated sequence with one U+FFFD, not one per byte.
func TestReadRawUTF8ReplacesInvalidSequencesAsNodeDoes(t *testing.T) {
	file := filepath.Join(t.TempDir(), "truncated.txt")
	if err := os.WriteFile(file, []byte("a\xe2\x82b"), 0o600); err != nil {
		t.Fatal(err)
	}
	text, ok := NewSession().ReadRawUTF8(filepath.ToSlash(file))
	if want := "a\uFFFDb"; !ok || text != want {
		t.Fatalf("ReadRawUTF8 = %q, %v; want %q, true", text, ok, want)
	}
}
