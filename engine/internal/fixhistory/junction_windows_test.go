package fixhistory

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func junction(t *testing.T, link, target string) {
	t.Helper()
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, output)
	}
}

// Node calls a junction a symbolic link; Go does not, so the refusals need their own check.
func TestJunctionsAreRefusedAsLinks(t *testing.T) {
	root, state := project(t)
	directory, err := Enable(root)
	if err != nil {
		t.Fatal(err)
	}

	moved := directory + "-moved"
	if err := os.Rename(directory, moved); err != nil {
		t.Fatal(err)
	}
	junction(t, directory, moved)
	if _, err := Existing(root, ""); err == nil || err.Error() != "Expected a private, user-owned Loadwise history path: "+directory {
		t.Fatal("linked store:", err)
	}

	linked := filepath.Join(filepath.Dir(state), "linked-state")
	junction(t, linked, state)
	t.Setenv("LOCALAPPDATA", linked)
	want := "Linked Loadwise state base. Set LOCALAPPDATA to an absolute user-owned state directory outside this project."
	if _, err := Existing(root, ""); err == nil || err.Error() != want {
		t.Fatal("linked base:", err)
	}
}
