package replay

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"

	"github.com/loadwise-dev/loadwise/engine/internal/privatedir"
)

// errUntrusted is an entry file that another account could have written, that is a link or has a second name.
var errUntrusted = errors.New("replay: the stored result is not a private file")

// ownPrivateFile reports whether info is a regular file. A file's owner and rights are not in its listing:
// openTrusted asks the opened file for them, and refuses links and second names.
func ownPrivateFile(info os.FileInfo) bool {
	return info.Mode().IsRegular()
}

// openTrusted opens an entry file for reading without following a link, and only if it is a plain file with one
// name that belongs to the user and that no other account can write: a profile can grant another account rights
// that every file in it inherits. It lets another check replace the entry meanwhile, which os.Open on Windows
// would block.
func openTrusted(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(extendedPath(path))
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	var information windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &information); err != nil {
		windows.CloseHandle(handle)
		return nil, err
	}
	plain := information.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) == 0
	if !plain || information.NumberOfLinks != 1 || !privatedir.PrivateHandle(handle) {
		windows.CloseHandle(handle)
		return nil, errUntrusted
	}
	return os.NewFile(uintptr(handle), path), nil
}
