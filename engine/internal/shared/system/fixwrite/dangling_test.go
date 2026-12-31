package fixwrite

// A link whose destination does not exist yet: a junction on Windows, a symbolic link elsewhere. A write must see where
// it leads, and must not replace it.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestADanglingLinkIsResolvedAndNeverReplaced(t *testing.T) {
	root, outside := realFolder(t), realFolder(t)
	link, destination := filepath.Join(root, "dangling"), filepath.Join(outside, "missing")
	linkFolder(t, destination, link)

	for requested, expected := range map[string]string{link: destination,
		filepath.Join(link, "new", "file.ts"): filepath.Join(destination, "new", "file.ts")} {
		if resolved, err := RealTarget(requested); err != nil || resolved != expected {
			t.Errorf("%s resolves to %q %v, want %q", requested, resolved, err, expected)
		}
	}
	requireFailure(t, writeResolvedFileAtomic(link, "x", nil, nil), "Refusing to replace a symbolic link")

	// Written where the link leads, as the TypeScript writer does; the link itself stays.
	if err := WriteFileAtomic(link, "written", nil); err != nil {
		t.Fatal(err)
	}
	if !isLink(link) {
		t.Error("the link was replaced")
	}
	if text, err := os.ReadFile(destination); err != nil || string(text) != "written" {
		t.Errorf("%q %v", text, err)
	}
}
