package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRawTextIsWhatTheDiskHolds(t *testing.T) {
	root := filepath.ToSlash(t.TempDir())
	const limit = 16
	texts := map[string]string{"utf16.ts": "\xff\xfea\x00", "mark.txt": "\xef\xbb\xbfab", "short.txt": "b", "empty.txt": ""}
	for name, text := range texts {
		if err := os.WriteFile(root+"/"+name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(root+"/large.txt", make([]byte, limit+1), 0o644); err != nil {
		t.Fatal(err)
	}
	fileSystem := newDiskScanFS()
	var buffer []byte
	source, _ := fileSystem.RawText(root+"/utf16.ts", &buffer, limit)
	for name, want := range texts {
		if got, read := fileSystem.RawText(root+"/"+name, &buffer, limit); !read || string(got) != want {
			t.Errorf("%s: %q, %v; want %q", name, got, read, want)
		}
	}
	if string(source) != texts["utf16.ts"] {
		t.Errorf("a later read changed the text the scan keeps: %q", source)
	}
	for _, name := range []string{"large.txt", "missing.txt", "."} {
		if _, read := fileSystem.RawText(root+"/"+name, &buffer, limit); read {
			t.Errorf("%s was read", name)
		}
	}
}
