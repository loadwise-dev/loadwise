package tsconfig

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
)

type brokenHost struct{ Host }

func panicOf(work func()) (failure any) {
	defer func() { failure = recover() }()
	work()
	return nil
}

func TestAPanicWhileParsingConfigsReachesTheCaller(t *testing.T) {
	if panicOf(func() { ParseAll([]string{"/a.json", "/b.json", "/c.json"}, brokenHost{}) }) == nil {
		t.Error("the failure of a parser was lost")
	}
}

// Without the panic the folder would look empty, and its files would be left out without a word.
func TestAPanicOfAPrefetchedListingReachesEveryReader(t *testing.T) {
	directory := t.TempDir()
	// A zero value cannot remember a listing, so reading one panics.
	host := OSHostSharing(directory, &files.Directories{}).(*osHost)
	host.PrefetchDirectories([]string{directory})
	for range 2 {
		if panicOf(func() { host.ReadDir(directory) }) == nil {
			t.Error("a failed listing was taken for an empty folder")
		}
	}
}
