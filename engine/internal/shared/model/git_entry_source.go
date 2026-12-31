// The listing of a directory's entries as Git records them.
package model

import "github.com/loadwise-dev/loadwise/engine/internal/jskit"

// GitEntries are the paths Git lists under a directory, relative to it; `Links` holds the ones Git records as
// symbolic links.
type GitEntries struct {
	Entries []string
	Links   *jskit.Set[string]
}

// GitEntrySource returns nil when undefined.
type GitEntrySource func(directory string) *GitEntries
