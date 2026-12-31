//go:build windows

package fixwrite

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

const shareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

func identityOfHandle(handle windows.Handle, path string, isLink func() bool) (fileIdentity, error) {
	var information windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &information); err != nil {
		return fileIdentity{}, &os.PathError{Op: "lstat", Path: path, Err: err}
	}
	directory := information.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	reparsePoint := information.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	return fileIdentity{
		device: uint64(information.VolumeSerialNumber),
		file:   uint64(information.FileIndexHigh)<<32 | uint64(information.FileIndexLow),
		links:  uint64(information.NumberOfLinks),
		size:   int64(information.FileSizeHigh)<<32 | int64(information.FileSizeLow),
		// A file kept in the cloud is a reparse point too, and an ordinary file to its readers.
		regular: !directory && !(reparsePoint && isLink()),
	}, nil
}

// identityOfPath is lstat: a link is described itself, not what it points at.
func identityOfPath(path string) (fileIdentity, error) {
	handle, err := openHandle(path, 0, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if err != nil {
		return fileIdentity{}, &os.PathError{Op: "lstat", Path: path, Err: err}
	}
	defer windows.CloseHandle(handle)
	return identityOfHandle(handle, path, func() bool { return isSymbolicLink(path) })
}

func identityOfOpenFile(file *os.File) (fileIdentity, error) {
	return identityOfHandle(windows.Handle(file.Fd()), file.Name(), func() bool { return isSymbolicLink(file.Name()) })
}

// isSymbolicLink is also true for a path that is gone: what it named is then unknown.
func isSymbolicLink(path string) bool {
	if isLink(path) {
		return true
	}
	_, err := os.Lstat(path)
	return err != nil
}

func openHandle(path string, access, flags uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return windows.InvalidHandle, err
	}
	return windows.CreateFile(name, access, shareAll, nil, windows.OPEN_EXISTING, flags, 0)
}

// openShared opens an existing file as Node does: others may rename or delete it meanwhile, which os.OpenFile forbids.
func openShared(path string, access, flags uint32) (*os.File, error) {
	handle, err := openHandle(path, access, flags|windows.FILE_ATTRIBUTE_NORMAL)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

// openNoFollow opens an existing file without following a link in its last part.
func openNoFollow(path string, write bool) (*os.File, error) {
	access := uint32(windows.GENERIC_READ)
	if write {
		access |= windows.GENERIC_WRITE
	}
	return openShared(path, access, windows.FILE_FLAG_OPEN_REPARSE_POINT)
}

// openForRead opens an existing file.
func openForRead(path string) (*os.File, error) {
	return openShared(path, windows.GENERIC_READ, 0)
}

// writeAccess is fs.accessSync(file, W_OK), which on Windows asks for the read-only attribute alone.
func writeAccess(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return &os.PathError{Op: "access", Path: path, Err: err}
	}
	attributes, err := windows.GetFileAttributes(name)
	if err != nil {
		return &os.PathError{Op: "access", Path: path, Err: err}
	}
	if attributes&windows.FILE_ATTRIBUTE_READONLY != 0 && attributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return &os.PathError{Op: "access", Path: path, Err: syscall.ERROR_ACCESS_DENIED}
	}
	return nil
}

// processExists is process.kill(pid, 0) of libuv on Windows: only a process that is gone or has exited is dead.
func processExists(pid int) bool {
	const stillActive = 259
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return !errors.Is(err, windows.ERROR_INVALID_PARAMETER)
	}
	defer windows.CloseHandle(handle)
	var code uint32
	return windows.GetExitCodeProcess(handle, &code) != nil || code == stillActive
}

// fileOwnership is what a replacement takes over from the file it replaces. Windows has no owner to carry over here:
// the new file inherits the access rules of its folder, as with Node.
type fileOwnership struct{ mode uint32 }

func ownershipOf(path string) (fileOwnership, error) {
	info, err := os.Stat(path)
	if err != nil {
		return fileOwnership{}, err
	}
	return fileOwnership{mode: uint32(info.Mode().Perm())}, nil
}

func applyOwnership(file *os.File, ownership fileOwnership) error {
	return file.Chmod(os.FileMode(ownership.mode))
}

// linksUnavailable is true when the volume or a system policy does not allow hard links.
func linksUnavailable(err error) bool {
	for _, unavailable := range []error{
		windows.ERROR_ACCESS_DENIED, windows.ERROR_INVALID_FUNCTION, windows.ERROR_NOT_SUPPORTED, windows.ERROR_PRIVILEGE_NOT_HELD,
	} {
		if errors.Is(err, unavailable) {
			return true
		}
	}
	return false
}

// readOnlyTarget is true for an access failure that means the file cannot be written.
func readOnlyTarget(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_WRITE_PROTECT)
}
