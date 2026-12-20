package fixwrite

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAtomicWrite(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "AGENTS.md")
	if err := WriteFileAtomic(target, "first", nil); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(target, "second", nil); err != nil {
		t.Fatal(err)
	}
	if contents, _ := os.ReadFile(target); string(contents) != "second" {
		t.Errorf("contents: %q", contents)
	}
	entries, _ := os.ReadDir(directory)
	if len(entries) != 1 {
		t.Errorf("a temporary file was left behind: %v", entries)
	}
	long := TemporarySibling(filepath.Join(directory, strings.Repeat("x", 300)))
	if !strings.HasPrefix(filepath.Base(long), ".loadwise-") || len(filepath.Base(long)) > maximumFilenameBytes {
		t.Errorf("a long name falls back to the short form: %q", long)
	}
	short := filepath.Base(TemporarySibling(target))
	if !strings.HasPrefix(short, ".AGENTS.md.") || !strings.HasSuffix(short, ".tmp") {
		t.Errorf("temporary name: %q", short)
	}
}
