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
	if err := os.MkdirAll(directory, ownerOnly); err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return nil, err
	}
	if !ownClosedFolder(real) || !closedWay(filepath.Dir(real), false) {
		return nil, errNotPrivate
	}
	return &Folder{Path: real}, nil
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
