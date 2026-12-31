package fix

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
)

func requireReversalError(t *testing.T, root, id, part string) {
	t.Helper()
	if err := reverseNow(root, id); err == nil || !strings.Contains(err.Error(), part) {
		t.Errorf("reversing %s: %v, expected %q", id, err, part)
	}
}

// A run is taken back whole: a file it created goes only while it is as the run left it, and only its own receipt counts.
func TestReversalOfARunThatCreatedAFile(t *testing.T) {
	const generated = "generated\r\nwithout final newline"
	root, history, _ := recordedProject(t)
	writeText := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeText("first.txt", generated)
	writeText("second.txt", "updated\r\n")
	before := "original\r\n"
	result := fixhistory.BulkResult{Applied: []*jsv.Object{fixOf("test", replace("second.txt", 1, "original", "updated"))}}
	record := func(updates []fixhistory.FileUpdate) string {
		id, err := fixhistory.RecordBulk(root, result, updates, nil, &bytes.Buffer{})
		if err != nil || id == "" {
			t.Fatal(id, err)
		}
		return id
	}
	legacy := record(nil)
	id := record([]fixhistory.FileUpdate{
		{File: filepath.Join(root, "first.txt"), After: generated},
		{File: filepath.Join(root, "second.txt"), Before: &before, After: "updated\r\n"},
	})
	requireReversalError(t, root, legacy, "legacy receipt")
	requireReversalError(t, project(t, map[string]string{"package.json": "{}"}), id, "No unique matching")

	receipt := filepath.Join(history, id+".json")
	evidence, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := jsv.Parse(string(evidence))
	if err != nil {
		t.Fatal(err)
	}
	proof := parsed.(*jsv.Object).Object("reversal")
	files, _ := proof.Array("files")
	proof.Set("files", files[:1])
	if err := os.WriteFile(receipt, []byte(jsv.MustStringify(parsed, 0)), 0o600); err != nil {
		t.Fatal(err)
	}
	if reverseNow(root, id) == nil {
		t.Error("a truncated receipt was used")
	}
	requireTexts(t, root, generated, "updated\r\n")
	if err := os.WriteFile(receipt, evidence, 0o600); err != nil {
		t.Fatal(err)
	}

	writeText("first.txt", generated+"\r\nextra")
	if reverseNow(root, id) == nil {
		t.Error("an edited new file was removed")
	}
	requireTexts(t, root, generated+"\r\nextra", "updated\r\n")

	writeText("first.txt", generated)
	if err := reverseNow(root, id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, "first.txt")); !os.IsNotExist(err) {
		t.Error("the file the run created is still there:", err)
	}
	if text := textOf(t, root, "second.txt"); text != before {
		t.Errorf("second.txt is %q", text)
	}
}
