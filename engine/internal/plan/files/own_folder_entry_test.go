package files

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const mostListings = 10

// brokenIndexes answers for each folder with fixed entries and stops the test once folders are listed over and over.
type brokenIndexes struct {
	t       *testing.T
	entries map[string][]string
	listed  int
}

func (source *brokenIndexes) GitEntries(directory string) (GitEntries, bool) {
	if source.listed++; source.listed > mostListings {
		source.t.Fatal("the same folders were listed again and again")
	}
	return GitEntries{Entries: source.entries[filepath.Base(directory)]}, true
}

// Git prints the names of a damaged index as they are, so an entry can be the listed folder itself or a folder outside.
func TestEntryOutsideTheListedFolderIsLeftOut(t *testing.T) {
	root := filepath.Join(t.TempDir(), "root")
	for _, folder := range []string{"first", "second"} {
		if err := os.MkdirAll(filepath.Join(root, folder, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, folder, "app.js"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	source := &brokenIndexes{t: t, entries: map[string][]string{
		"root":   {"first/", "second/", "./"},
		"first":  {"./", "../second", "app.js"},
		"second": {".", "../first", "app.js"},
	}}
	found, err := List(root, Options{Git: source})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(found)
	if want := []string{"first/app.js", "second/app.js"}; !slices.Equal(found, want) {
		t.Errorf("found %q, want %q", found, want)
	}
}
