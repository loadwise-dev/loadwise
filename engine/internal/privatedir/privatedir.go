// Package privatedir finds the folder for files that are later trusted as the engine's own: stored check results,
// which decide what a check prints, and compiled native code, which is run. Such a folder may be written only by
// the account the engine runs as and by the system's own accounts, which can write anywhere already. A folder
// that anyone else could have written to is never used; the caller then works without its cache.
package privatedir

import "errors"

// errNotPrivate is a folder that another account owns or can write to, or that is not a plain folder.
var errNotPrivate = errors.New("privatedir: the folder is not private to the user")

// errRelative is a folder named by a relative path, which would be private only in one working directory.
var errRelative = errors.New("privatedir: the folder's path is not absolute")

// Folder is a private folder.
type Folder struct {
	// Path is where the folder really lies, with every link on the way to it resolved, so that a link changed
	// later cannot lead its user elsewhere.
	Path string
	held hold
}
