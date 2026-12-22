//go:build !windows

package pgquery

import (
	"os"
	"testing"
)

// openToOthers lets every account write in the folder.
func openToOthers(t *testing.T, directory string) {
	t.Helper()
	if err := os.Chmod(directory, 0o777); err != nil {
		t.Fatal(err)
	}
}
