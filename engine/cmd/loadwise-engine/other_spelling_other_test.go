//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// otherSpelling is a symlink to the folder.
func otherSpelling(t *testing.T, folder string) string {
	t.Helper()
	link := filepath.Join(t.TempDir(), "linked")
	if err := os.Symlink(folder, link); err != nil {
		t.Fatal(err)
	}
	return link
}
