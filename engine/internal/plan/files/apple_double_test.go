package files

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestListLeavesOutAppleDoubleCompanions(t *testing.T) {
	root := t.TempDir()
	companion := "\x00\x05\x16\x07\x00\x02\x00\x00Mac OS X        "
	for name, content := range map[string]string{
		"src/app.js":        "export const one = 1;\n",
		"src/._app.js":      companion,
		"src/._helper.js":   "export const two = 2;\n",
		"src/._short.js":    "\x00\x05",
		"src/companion.bin": companion,
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	listed, err := List(root, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"src/._helper.js", "src/._short.js", "src/app.js", "src/companion.bin"}
	if !slices.Equal(listed, want) {
		t.Errorf("listed %v, want %v", listed, want)
	}
}
