package editorserver

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func junction(t *testing.T, link, target string) {
	t.Helper()
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, output)
	}
}

func TestDismissalsRefuseJunctions(t *testing.T) {
	for _, test := range []struct{ name, linked, problem string }{
		{"the dismissal file", ".loadwise/dismissed.json", "is a symbolic link"},
		{"the folder holding it", ".loadwise", "resolves outside the workspace folder"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, outside := t.TempDir(), t.TempDir()
			store := newDismissals(root, func(string) {})
			link := filepath.Join(root, filepath.FromSlash(test.linked))
			if filepath.Base(store.filename) != "dismissed.json" {
				t.Fatalf("unexpected dismissal file %s", store.filename)
			}
			if err := os.MkdirAll(filepath.Dir(link), 0o777); err != nil {
				t.Fatal(err)
			}
			junction(t, link, outside)
			_, err := store.write(addDismissal(dismissalEntry{file: filepath.Join(root, "a.ts"), ruleID: "rule"}))
			if err == nil || !strings.Contains(err.Error(), test.problem) {
				t.Fatalf("write through a junction: %v", err)
			}
			if written, err := os.ReadDir(outside); err != nil || len(written) != 0 {
				t.Fatalf("the junction's target was written: %v %v", written, err)
			}
			if test.linked == ".loadwise" && isRealPathInside(root, store.filename) {
				t.Fatal("a path through a junction counts as inside the folder")
			}
		})
	}
}
