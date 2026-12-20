package engine

import (
	"fmt"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const (
	guardQueryEntry       = "guard-queries.check"
	emptyDirectoryListing = "emptyDirectoryListing"
)

// The guard test stubs readdir after program construction and asserts that a non-query never reaches it.
type guardFixtureFS struct {
	vfs.FS
	listings int
}

func (fs *guardFixtureFS) GetAccessibleEntries(string) vfs.Entries {
	fs.listings++
	return vfs.Entries{}
}

func wrapGuardListing(golden *fixtureGolden, program *rule.Program) *guardFixtureFS {
	if golden.Entry != guardQueryEntry || string(golden.Policy[emptyDirectoryListing]) != "true" {
		return nil
	}
	wrapped := &guardFixtureFS{FS: program.FS}
	program.FS = wrapped
	return wrapped
}

func (fs *guardFixtureFS) verify() error {
	if fs != nil && fs.listings != 0 {
		return fmt.Errorf("guard check listed directories %d times, expected none", fs.listings)
	}
	return nil
}
