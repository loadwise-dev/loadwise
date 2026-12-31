package fixwrite

import "os"

// WriteResolvedFileAtomic is writeResolvedFileAtomic: it replaces target itself and refuses a link.
// assertStillReplaceable runs before every rename attempt and returns an error to keep the file.
func WriteResolvedFileAtomic(target, text string, assertStillReplaceable func() error) error {
	return writeResolvedFileAtomic(target, text, nil, assertStillReplaceable)
}

// HardLinkCount is the nlink of a file.
func HardLinkCount(path string, info os.FileInfo) uint64 { return uint64(hardLinkCount(path, info)) }

// IsLink is lstat(path).isSymbolicLink() of Node: true for a Windows junction, false for a file kept in the cloud.
func IsLink(path string) bool { return isLink(path) }
