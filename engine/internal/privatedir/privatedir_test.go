package privatedir

import (
	"path/filepath"
	"testing"
)

// The check runs at the start of a check that replays or parses SQL: it has to stay well below a millisecond.
func BenchmarkOpenAnExistingFolder(b *testing.B) {
	directory := filepath.Join(b.TempDir(), "loadwise", "cache")
	for b.Loop() {
		folder, err := Open(directory)
		if err != nil {
			b.Fatal(err)
		}
		folder.Close()
	}
}
