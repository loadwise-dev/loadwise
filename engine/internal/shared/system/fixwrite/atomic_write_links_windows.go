//go:build windows

package fixwrite

import (
	"os"
	"syscall"
)

// hardLinkCount is `stat.nlink`: Windows reports it through the file handle.
func hardLinkCount(path string, _ os.FileInfo) uint64 {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 1
	}
	handle, err := syscall.CreateFile(name, 0, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil,
		syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 1
	}
	defer syscall.CloseHandle(handle)
	var information syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(handle, &information); err != nil {
		return 1
	}
	return uint64(information.NumberOfLinks)
}
