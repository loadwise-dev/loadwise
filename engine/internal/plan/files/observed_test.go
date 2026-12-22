package files

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// A walk up from a project asks whether each folder on the way is a plain entry of the one above. That depends on
// the one entry: recorded as a listing, every folder above a project, the user's home among them, would have to
// keep its entries for a stored result to stay valid.
func TestAskingAboutOneEntryDoesNotRecordTheListing(t *testing.T) {
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "project"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "file.txt"), []byte("text"), 0o644); err != nil {
		t.Fatal(err)
	}
	directories := NewDirectories()
	slashed := filepath.ToSlash(base)

	observed.Start()
	folder, _ := directories.PlainEntry(slashed, "project")
	file, _ := directories.PlainEntry(slashed, "file.txt")
	absent, known := directories.PlainEntry(slashed, "absent")
	directories.PlainEntry(slashed, "PROJEC~1")
	directories.PlainEntry(slashed, "FILE.TXT")
	record := observed.Stop()
	if !folder || !file || absent || !known {
		t.Fatalf("PlainEntry answered %v, %v and %v (known: %v), want true, true and a known false", folder, file, absent, known)
	}
	if kind := record.Paths[base]; kind&observed.Content != 0 {
		t.Errorf("the folder is recorded as %b, want no listing", kind)
	}
	for name, answer := range map[string]observed.Kind{"project": observed.IsDirectory, "file.txt": observed.IsFile, "absent": observed.Missing} {
		if kind := record.Paths[filepath.Join(base, name)]; kind&answer == 0 || kind&observed.Unanswered != 0 {
			t.Errorf("%s is recorded as %b, want the answer %b", name, kind, answer)
		}
	}

	// Windows may find an entry under a short name or in another case, so nothing is known to be missing there.
	for _, name := range []string{"PROJEC~1", "FILE.TXT"} {
		if kind := record.Paths[filepath.Join(base, name)]; kind&observed.Missing != 0 {
			t.Errorf("%s is recorded as %b, want no claim that it is missing", name, kind)
		}
	}

	observed.Start()
	directories.Sorted(base)
	record = observed.Stop()
	if kind := record.Paths[base]; kind&observed.Content == 0 {
		t.Errorf("a caller that takes the listing recorded %b, want the listing", kind)
	}

	observed.Start()
	_, size, _ := directories.RegularFile(filepath.Join(base, "file.txt"))
	record = observed.Stop()
	if kind := record.Paths[filepath.Join(base, "file.txt")]; size != 4 || kind&observed.Entry == 0 {
		t.Errorf("a size of %d taken from the listing recorded %b for the file, want the file itself", size, kind)
	}
}
