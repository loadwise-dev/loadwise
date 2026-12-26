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

// The target of a write is where the native realpath points, which also follows a Windows junction.
func TestAtomicWriteFollowsTheRealPath(t *testing.T) {
	directory := t.TempDir()
	alias, target := filepath.Join(directory, "alias.md"), filepath.Join(directory, "target.md")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	original := realpath
	t.Cleanup(func() { realpath = original })
	realpath = func(path string) (string, error) {
		if path == alias {
			return target, nil
		}
		return original(path)
	}
	if err := WriteFileAtomic(alias, "new", nil); err != nil {
		t.Fatal(err)
	}
	if contents, _ := os.ReadFile(target); string(contents) != "new" {
		t.Errorf("contents: %q", contents)
	}
}
