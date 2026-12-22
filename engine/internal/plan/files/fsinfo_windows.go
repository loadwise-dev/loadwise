package files

import (
	"errors"
	"io/fs"
	"strings"
	"syscall"
	"unsafe"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

const fileAttributeDevice = 0x40

func attributesOf(info fs.FileInfo) (uint32, bool) {
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		return 0, false
	}
	return data.FileAttributes, true
}

// direntKind follows libuv's scandir, which reads only the attributes: any reparse point is a link.
func direntKind(entry fs.DirEntry) kind {
	info, err := entry.Info()
	if err != nil {
		return modeKind(entry.Type())
	}
	attributes, ok := attributesOf(info)
	if !ok {
		return modeKind(info.Mode())
	}
	switch {
	case attributes&fileAttributeDevice != 0:
		return kindOther
	case attributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0:
		return kindLink
	case attributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0:
		return kindDirectory
	}
	return kindFile
}

// NTFS already lists names in its own order, which Node keeps.
func sortListing([]dirent) {}

// lstatKind is fs.lstatSync(path, { throwIfNoEntry: false }) as libuv answers it: a reparse point it can read as a
// link (a symbolic link or junction) is a link; any other one is stat'ed through.
func lstatKind(path string) (kind, error) {
	info, err := observed.Lstat(path)
	if err != nil {
		if missing(err) {
			return kindMissing, nil
		}
		return kindMissing, newNodeError(err, "lstat", path)
	}
	attributes, ok := attributesOf(info)
	if !ok {
		return modeKind(info.Mode()), nil
	}
	if attributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		if _, err := observed.Readlink(path); err == nil {
			return kindLink, nil
		}
		if info, err = observed.Stat(path); err != nil {
			if missing(err) {
				return kindMissing, nil
			}
			return kindMissing, newNodeError(err, "lstat", path)
		}
		if attributes, ok = attributesOf(info); !ok {
			return modeKind(info.Mode()), nil
		}
	}
	if attributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return kindDirectory, nil
	}
	return kindFile, nil
}

// errorCode maps a Windows error as libuv's uv_translate_sys_error does, for the codes the inventory tells apart.
func errorCode(err error) string {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		if errors.Is(err, fs.ErrNotExist) {
			return "ENOENT"
		}
		return ""
	}
	switch errno {
	case syscall.ERROR_FILE_NOT_FOUND, syscall.ERROR_PATH_NOT_FOUND, 123 /* ERROR_INVALID_NAME */, 15, /* ERROR_INVALID_DRIVE */
		161 /* ERROR_BAD_PATHNAME */, 53 /* ERROR_BAD_NETPATH */, 67 /* ERROR_BAD_NET_NAME */, 1231, /* ERROR_NETWORK_UNREACHABLE */
		syscall.ERROR_MOD_NOT_FOUND:
		return "ENOENT"
	case 267: // ERROR_DIRECTORY
		return "ENOTDIR"
	case syscall.ERROR_ACCESS_DENIED, 1314: // ERROR_PRIVILEGE_NOT_HELD
		return "EPERM"
	case 998, 1920, 740: // ERROR_NOACCESS, ERROR_CANT_ACCESS_FILE, ERROR_ELEVATION_REQUIRED
		return "EACCES"
	case 32, 33: // ERROR_SHARING_VIOLATION, ERROR_LOCK_VIOLATION
		return "EBUSY"
	case 1921: // ERROR_CANT_RESOLVE_FILENAME
		return "ELOOP"
	case 206: // ERROR_FILENAME_EXCED_RANGE
		return "ENAMETOOLONG"
	}
	return "UNKNOWN"
}

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procGetFinalPathNameByHandle = kernel32.NewProc("GetFinalPathNameByHandleW")
)

func openForQuery(path string) (syscall.Handle, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return syscall.InvalidHandle, err
	}
	handle, err := syscall.CreateFile(name, 0, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	observed.Looked(path, err)
	return handle, err
}

// realpathNative is fs.realpathSync.native: the final path name, on-disk case included, without the `\\?\` prefix.
func realpathNative(path string) (string, error) {
	handle, err := openForQuery(path)
	if err != nil {
		return "", err
	}
	defer syscall.CloseHandle(handle)
	buffer := make([]uint16, 512)
	for {
		size, _, callErr := procGetFinalPathNameByHandle.Call(uintptr(handle), uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)), 0)
		if size == 0 {
			return "", callErr
		}
		if int(size) < len(buffer) {
			final := syscall.UTF16ToString(buffer[:size])
			if rest, ok := strings.CutPrefix(final, `\\?\UNC\`); ok {
				return `\\` + rest, nil
			}
			return strings.TrimPrefix(final, `\\?\`), nil
		}
		buffer = make([]uint16, size)
	}
}

// deviceOf is fs.statSync(path).dev: the volume serial number.
func deviceOf(path string) (uint64, error) {
	handle, err := openForQuery(path)
	if err != nil {
		return 0, err
	}
	defer syscall.CloseHandle(handle)
	var information syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(handle, &information); err != nil {
		return 0, err
	}
	return uint64(information.VolumeSerialNumber), nil
}

// fileKey is fileKey of file-key.ts: a resolved path, lower-cased on Windows.
func fileKey(path string) string {
	return strings.ToLower(path)
}
