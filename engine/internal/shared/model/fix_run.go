// Types of a fix run: the fixes and the file updates they make.
package model

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// FixableFinding is a finding that carries a generated fix (`finding.fix` is a FindingFix).
type FixableFinding = *rule.Finding

// UpdateHunk is a file's rows a fix change replaced: `Removed` rows of the original from `Row` became `Added` rows.
type UpdateHunk struct {
	Key     string
	Row     int
	Removed int
	Added   int
}

// FileUpdate is a file's new text, held until every fix of the run has been checked; `Before` is nil for a created
// file.
type FileUpdate struct {
	File   string
	Before *string
	After  string
}

// FileRemoval removes a file whose text still equals the recorded postimage. Its `after` is always undefined.
type FileRemoval struct {
	File   string
	Before string
}

// ProjectEdit is a FileUpdate or a FileRemoval: exactly one of the two is set.
type ProjectEdit struct {
	Update  *FileUpdate
	Removal *FileRemoval
}

type HunkedFileUpdate struct {
	FileUpdate
	Hunks []UpdateHunk
}

// FormattedHunk is one change as it reads in the formatted file.
type FormattedHunk struct {
	Line   int
	Before string
	After  string
}

// FormattedUpdates holds the formatted text by file, and by hunk key each change as it now reads.
type FormattedUpdates struct {
	Texts *jskit.Map[string, string]
	Hunks *jskit.Map[string, FormattedHunk]
}
