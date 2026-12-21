package system

import (
	"strconv"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

func TestEntryNamed(t *testing.T) {
	entries := direntsOf(vfs.Entries{Files: []string{"b.ts", "B.ts", "😀.ts", "\ufb00.ts", "a.ts"}, Directories: []string{"Lib"}})
	for _, entry := range entries {
		if found, ok := entryNamed(entries, entry.Name, true); !ok || found != entry {
			t.Errorf("entryNamed(%q) = %v %v", entry.Name, found, ok)
		}
	}
	if found, ok := entryNamed(entries, "lib", false); !ok || found.Name != "Lib" {
		t.Errorf("a case-insensitive file system matches another spelling, got %v %v", found, ok)
	}
	if _, ok := entryNamed(entries, "lib", true); ok {
		t.Error("a case-sensitive file system must not match another spelling")
	}
	if _, ok := entryNamed(entries, "absent", false); ok {
		t.Error("an absent name matched")
	}
}

func BenchmarkLookUpEveryEntryOfAFlatDirectory(b *testing.B) {
	names := make([]string, 5_000)
	for index := range names {
		names[index] = "icon-" + strconv.Itoa(index) + ".tsx"
	}
	entries := direntsOf(vfs.Entries{Files: names})
	for range b.N {
		for _, name := range names {
			if _, found := entryNamed(entries, name, false); !found {
				b.Fatal(name)
			}
		}
	}
}
