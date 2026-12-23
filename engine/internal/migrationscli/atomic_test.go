package migrationscli

import (
	"os"
	"testing"
)

func TestMigrationBaselineReplacedAtomically(t *testing.T) {
	dir := t.TempDir()
	target := writeFile(t, dir, "loadwise.migrations-baseline.json", "old")
	old, err := os.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	before, err := old.Stat()
	old.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writeBaselineFile(target, nil); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(before, after) {
		t.Fatal("baseline was truncated in place")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("unexpected baseline siblings: %v (%v)", entries, err)
	}
}
