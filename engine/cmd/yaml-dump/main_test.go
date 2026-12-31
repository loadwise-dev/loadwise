package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLastOutputWins(t *testing.T) {
	directory := t.TempDir()
	first := filepath.Join(directory, "first")
	last := filepath.Join(directory, "last")
	missing := filepath.Join(directory, "missing")
	if err := run([]string{"--out", first, "--out", last, missing}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatal("overridden output should remain untouched")
	}
	if content, err := os.ReadFile(last); err != nil || !strings.Contains(string(content), "unreadable") {
		t.Fatalf("output = %q, err = %v", content, err)
	}
}

func TestDumpPathsReportsFlushFailure(t *testing.T) {
	output, err := os.CreateTemp(t.TempDir(), "closed")
	if err != nil {
		t.Fatal(err)
	}
	if err := output.Close(); err != nil {
		t.Fatal(err)
	}
	if err := dumpPaths(output, []string{output.Name()}); err == nil {
		t.Fatal("flush into a closed file should fail")
	}
}
