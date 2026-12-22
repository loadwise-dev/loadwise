package replay

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// errUntrusted is an entry file that is a link or has a second name.
var errUntrusted = errors.New("replay: the stored result is not a plain file")

// ownPrivateFile reports whether info is a regular file. Windows has no owner or mode to compare: the store's
// folder lies inside the user's profile (checkrun.ReplayDirectory), and openTrusted refuses links and second names.
func ownPrivateFile(info os.FileInfo) bool {
	return info.Mode().IsRegular()
}

// openTrusted opens an entry file for reading without following a link, and only if it is a plain file with one
// name. It lets another check replace the entry meanwhile, which os.Open on Windows would block.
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
	if information.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 || information.NumberOfLinks != 1 {
		windows.CloseHandle(handle)
		return nil, errUntrusted
	}
	return os.NewFile(uintptr(handle), path), nil
}
