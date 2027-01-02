//go:build windows || linux || darwin

package watch

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestExternalConfigRewritePreservingSizeAndMtime(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "app")
	write(t, filepath.Join(root, "tsconfig.json"), `{"extends":"../base.json"}`)
	base := filepath.Join(parent, "base.json")
	modified := time.Unix(1700000000, 0)
	rewrite := func(contents string) {
		t.Helper()
		write(t, base, contents)
		if err := os.Chtimes(base, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	rewrite(`{"compilerOptions":{"checkJs":true }}`)
	watched := &inputs{root: root, polls: map[string]*polledFile{}}
	watched.update([]string{base})
	before := watched.polls[inputKey(base)].info
	if watched.pollFiles() {
		t.Fatal("unchanged registration triggered a scan")
	}
	// Separate the two writes even on filesystems that coalesce clock ticks.
	time.Sleep(25 * time.Millisecond)
	rewrite(`{"compilerOptions":{"checkJs":false}}`)
	after, err := os.Stat(base)
	if err != nil || !sameState(after, before) {
		t.Fatalf("expected unchanged identity, size and mtime: %v", err)
	}
	if !watched.pollFiles() || watched.pollFiles() {
		t.Fatal("expected exactly one update for the external rewrite")
	}
	watched.update(nil)
	rewrite(`{"compilerOptions":{"checkJs":true }}`)
	if watched.pollFiles() {
		t.Fatal("removed dependency still triggered a scan")
	}
}
