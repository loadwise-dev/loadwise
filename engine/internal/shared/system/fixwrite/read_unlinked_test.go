package fixwrite

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadUnlinkedFile(t *testing.T) {
	folder := t.TempDir()
	write := func(name, contents string) string {
		file := filepath.Join(folder, name)
		if err := os.WriteFile(file, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
		return file
	}
	file, other := write("a.py", "one"), write("b.py", "two")
	if contents, ok, _, err := ReadUnlinkedFile(file, 3); !ok || string(contents) != "one" || err != nil {
		t.Errorf("%q %v %v", contents, ok, err)
	}
	if _, ok, _, err := ReadUnlinkedFile(file, 2); ok || err != nil {
		t.Errorf("a file over the limit: %v %v", ok, err)
	}
	checked, err := identityOfPath(file)
	if err != nil {
		t.Fatal(err)
	}
	if contents, changed, err := readChecked(other, checked, 3); !changed || contents != nil || err != nil {
		t.Errorf("another file in its place: %q %v %v", contents, changed, err)
	}
	if err := os.Link(file, filepath.Join(folder, "second name.py")); err != nil {
		t.Skip("no hard links here")
	}
	if _, ok, _, err := ReadUnlinkedFile(file, 3); ok || err != nil {
		t.Errorf("a file with two names: %v %v", ok, err)
	}
}
