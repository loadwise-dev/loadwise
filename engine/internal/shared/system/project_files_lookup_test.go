package system

import (
	"strconv"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

func TestEntryNamed(t *testing.T) {
	entries := direntsOf(vfs.Entries{Files: []string{"b.ts", "B.ts", "😀.ts", "\ufb00.ts", "a.ts"}, Directories: []string{"Lib"}})
	listing := directoryLookup{entries: entries}
	for _, entry := range entries {
		if found, ok := listing.entryNamed(entry.Name, true); !ok || found != entry {
			t.Errorf("entryNamed(%q) = %v %v", entry.Name, found, ok)
		}
	}
	if found, ok := listing.entryNamed("lib", false); !ok || found.Name != "Lib" {
		t.Errorf("a case-insensitive file system matches another spelling, got %v %v", found, ok)
	}
	if _, ok := listing.entryNamed("lib", true); ok {
		t.Error("a case-sensitive file system must not match another spelling")
	}
	if _, ok := listing.entryNamed("absent", false); ok {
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
		listing := directoryLookup{entries: entries}
		for _, name := range names {
			if _, found := listing.entryNamed(name, false); !found {
				b.Fatal(name)
			}
		}
	}
}

func BenchmarkMissingNamesInFlatDirectory(b *testing.B) {
	names := make([]string, 5_000)
	for index := range names {
		names[index] = "row-" + strconv.Itoa(index) + ".tsx"
	}
	entries := direntsOf(vfs.Entries{Files: names})
	b.ResetTimer()
	for range b.N {
		listing := directoryLookup{entries: entries}
		for range 256 {
			if _, ok := listing.entryNamed("not-present.tsx", false); ok {
				b.Fatal("unexpected match")
			}
		}
	}
}

func TestRepeatedCaseProbesPreserveExactSpellingAndLinks(t *testing.T) {
	listing := directoryLookup{entries: direntsOf(vfs.Entries{
		Files:    []string{"a.ts", "A.ts", "Σ.ts", "İ.ts"},
		Symlinks: map[string]struct{}{"A.ts": {}},
	})}
	for range 20 {
		exact, ok := listing.entryNamed("a.ts", false)
		if !ok || !exact.isFile {
			t.Fatalf("exact = %+v, %v", exact, ok)
		}
		folded, ok := listing.entryNamed("a.TS", false)
		if !ok || !folded.isSymbolicLink {
			t.Fatalf("folded = %+v, %v", folded, ok)
		}
		if _, ok := listing.entryNamed("ς.ts", false); !ok {
			t.Fatal("final sigma should fold to sigma")
		}
		if _, ok := listing.entryNamed("i.ts", false); ok {
			t.Fatal("dotted I does not match plain i under EqualFold")
		}
		if _, ok := listing.entryNamed("a.TS", true); ok {
			t.Fatal("case-sensitive lookup used a folded entry")
		}
	}
}
