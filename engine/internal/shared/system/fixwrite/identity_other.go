//go:build !windows

package fixwrite

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func identityFrom(info os.FileInfo) (fileIdentity, error) {
	status, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fileIdentity{}, errors.New("the file system does not identify " + info.Name())
	}
	return fileIdentity{
		device: uint64(status.Dev), file: uint64(status.Ino), links: uint64(status.Nlink),
		size: info.Size(), regular: info.Mode().IsRegular(),
	}, nil
}

// identityOfPath is lstat: a link is described itself, not what it points at.
func identityOfPath(path string) (fileIdentity, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return fileIdentity{}, err
	}
	return identityFrom(info)
}

func identityOfOpenFile(file *os.File) (fileIdentity, error) {
	info, err := file.Stat()
	if err != nil {
		return fileIdentity{}, err
	}
	return identityFrom(info)
}

// openNoFollow opens an existing file without following a link in its last part and without waiting on a pipe.
func openNoFollow(path string, write bool) (*os.File, error) {
	access := os.O_RDONLY
	if write {
		access = os.O_RDWR
	}
	return os.OpenFile(path, access|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}

// openForRead opens an existing file without waiting on a pipe.
func openForRead(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

// writeAccess is fs.accessSync(file, W_OK).
func writeAccess(path string) error {
	if err := unix.Access(path, unix.W_OK); err != nil {
		return &os.PathError{Op: "access", Path: path, Err: err}
	}
	return nil
}

// processExists is process.kill(pid, 0): only ESRCH says the process is gone.
func processExists(pid int) bool {
	return !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

// fileOwnership is what a replacement takes over from the file it replaces.
type fileOwnership struct {
	mode     uint32
	owned    bool
	uid, gid int
}

func ownershipOf(path string) (fileOwnership, error) {
	info, err := os.Stat(path)
	if err != nil {
		return fileOwnership{}, err
	}
	status, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fileOwnership{mode: uint32(info.Mode().Perm())}, nil
	}
	return fileOwnership{mode: uint32(status.Mode) & permissionBits, owned: true, uid: int(status.Uid), gid: int(status.Gid)}, nil
}

// applyOwnership gives the open file its owner and mode. The replacement is a new file, so a run as root, common in
// containers, would take the file from its owner.
func applyOwnership(file *os.File, ownership fileOwnership) error {
	if ownership.owned {
		info, err := file.Stat()
		if err != nil {
			return err
		}
		if status, ok := info.Sys().(*syscall.Stat_t); ok && (int(status.Uid) != ownership.uid || int(status.Gid) != ownership.gid) {
			// Only root can give a file away, and some filesystems and containers refuse even that.
			_ = file.Chown(ownership.uid, ownership.gid)
		}
	}
	// Changing the owner can clear mode bits, so the mode comes last.
	return syscall.Fchmod(int(file.Fd()), ownership.mode)
}

// linksUnavailable is true when the file system or a system policy does not allow hard links.
func linksUnavailable(err error) bool {
	for _, unavailable := range []syscall.Errno{syscall.EACCES, syscall.EISDIR, syscall.ENOSYS, syscall.ENOTSUP, syscall.EOPNOTSUPP, syscall.EPERM} {
		if errors.Is(err, unavailable) {
			return true
		}
	}
	return false
}

// readOnlyTarget is true for an access failure that means the file cannot be written.
func readOnlyTarget(err error) bool {
	return errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EROFS)
}
