package fixhistory

import (
	"io/fs"
	"syscall"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// Node has no process.getuid on Windows, so ownership is not checked there.
func ownedAndClosed(fs.FileInfo) bool { return true }

func ownedStateBase(fs.FileInfo) bool { return true }

// LinkCount is fs.statSync(path).nlink.
func LinkCount(path string) (uint64, error) {
	handle, err := observed.Open(path)
	if err != nil {
		return 0, err
	}
	defer handle.Close()
	var information syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(syscall.Handle(handle.Fd()), &information); err != nil {
		return 0, err
	}
	return uint64(information.NumberOfLinks), nil
}
