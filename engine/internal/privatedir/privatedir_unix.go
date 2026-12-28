//go:build !windows

package privatedir

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

const (
	ownerOnly      = 0o700
	writableOthers = 0o022
	rootUser       = 0
)

// hold is nothing here: a folder that only its owner can write in cannot be exchanged by anyone else.
type hold struct{}

// Open returns directory as a private folder, making it if it is missing. It is private when the user owns it, no
// one else can write in it, and no other account could have exchanged a folder or a link on the way to it.
func Open(directory string) (*Folder, error) {
	if !filepath.IsAbs(directory) {
		return nil, errRelative
	}
	// The way is looked at before anything is made, so that a link someone else put there leads nowhere.
	if !closedWay(directory, true) {
		return nil, errNotPrivate
	}
	// Resolve the deepest existing prefix before creating missing directories so a user- or root-owned
	// symlink into a shared directory cannot cause os.MkdirAll to create subdirectories there.
	prefix, suffix, err := resolveExistingPrefix(directory)
	if err != nil {
		return nil, err
	}
	if !closedWay(prefix, false) {
		return nil, errNotPrivate
	}
	target := prefix
	if suffix != "" {
		target = filepath.Join(prefix, suffix)
	}
	if err := os.MkdirAll(target, ownerOnly); err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(target)
	if err != nil {
		return nil, err
	}
	if !ownClosedFolder(real) || !closedWay(filepath.Dir(real), false) {
		return nil, errNotPrivate
	}
	return &Folder{Path: real}, nil
}

// resolveExistingPrefix resolves the deepest existing prefix of path through symlinks and returns that
// real path alongside any missing trailing components.
func resolveExistingPrefix(path string) (string, string, error) {
	var missing []string
	current := filepath.Clean(path)
	for {
		_, err := os.Lstat(current)
		if err == nil {
			real, err := filepath.EvalSymlinks(current)
			if err != nil {
				return "", "", err
			}
			for left, right := 0, len(missing)-1; left < right; left, right = left+1, right-1 {
				missing[left], missing[right] = missing[right], missing[left]
			}
			return real, filepath.Join(missing...), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", "", err
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
}

// ownClosedFolder reports whether path is a folder of the user's that no one else can write in.
func ownClosedFolder(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && info.IsDir() && stat.Uid == uint32(os.Getuid()) && info.Mode().Perm()&writableOthers == 0
}

// closedWay reports whether no other account can exchange anything from path up to the root: every folder
// belongs to the user or the system and is closed to others' writes or sticky, where others can add names but
// not replace these. With links, a link the user or the system made may stand for a folder; a missing name is
// passed over, as it is about to be made.
func closedWay(path string, links bool) bool {
	for {
		info, err := os.Lstat(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false
		}
		if err == nil && !closedStep(info, links) {
			return false
		}
		above := filepath.Dir(path)
		if above == path {
			return true
		}
		path = above
	}
}

func closedStep(info os.FileInfo, links bool) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || (stat.Uid != uint32(os.Getuid()) && stat.Uid != rootUser) {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return links
	}
	return info.IsDir() && (info.Mode().Perm()&writableOthers == 0 || info.Mode()&os.ModeSticky != 0)
}

// Close ends the use of the folder.
func (folder *Folder) Close() {}
