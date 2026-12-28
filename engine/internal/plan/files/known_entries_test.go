package files

import (
	"os"
	"path/filepath"
	"testing"
)

func TestKnownFileAnswersFromAListingAlreadyRead(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "Page.html"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "folder"), 0o700); err != nil {
		t.Fatal(err)
	}
	directories := NewDirectories()
	page := filepath.Join(root, "Page.html")
	if _, known := directories.KnownFile(page); known {
		t.Error("answered for a folder nobody read")
	}
	if _, ok := directories.Read(root); !ok {
		t.Fatal("the folder was not read")
	}
	for name, want := range map[string]struct{ regular, known bool }{
		"Page.html": {true, true}, "folder": {false, true}, "missing": {false, true},
		// The disk may accept another spelling of a listed name.
		"page.html": {false, false}, "PAGE~1.HTM": {false, false},
	} {
		if regular, known := directories.KnownFile(filepath.Join(root, name)); regular != want.regular || known != want.known {
			t.Errorf("KnownFile(%s) = %v, %v", name, regular, known)
		}
	}
	for name, want := range map[string]struct{ exists, known bool }{
		"folder": {true, true}, "Page.html": {false, true}, "missing": {false, true}, "FOLDER": {false, false},
		"missing/below": {false, false}, "folder/": {true, true},
	} {
		if exists, known := directories.DirectoryExists(filepath.ToSlash(root) + "/" + name); exists != want.exists || known != want.known {
			t.Errorf("DirectoryExists(%s) = %v, %v", name, exists, known)
		}
	}
	if size, listed := directories.ListedFileSize(filepath.ToSlash(page)); size != 0 || !listed {
		t.Errorf("ListedFileSize = %d, %v", size, listed)
	}
	if _, listed := directories.ListedFileSize(filepath.ToSlash(filepath.Join(root, "folder"))); listed {
		t.Error("a folder was listed as a file")
	}
	var none *Directories
	if _, known := none.KnownFile(page); known {
		t.Error("no shared reads answered")
	}
}
