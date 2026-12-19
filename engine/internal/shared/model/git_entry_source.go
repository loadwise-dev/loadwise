// Port of lib/shared/types/git-entry-source.ts.
package model

import "github.com/microsoft/typescript-go/loadwise/internal/jskit"

// GitEntries are the paths Git lists under a directory, relative to it; `Links` holds the ones Git records as
// symbolic links.
type GitEntries struct {
	Entries []string
	Links   *jskit.Set[string]
}

// GitEntrySource returns nil when undefined.
type GitEntrySource func(directory string) *GitEntries
