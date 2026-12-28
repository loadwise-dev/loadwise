package checkrun

import (
	"os"
	"syscall"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// userStateDirectory is storageAt's check of the state base: Windows has no owner to compare.
func userStateDirectory(os.FileInfo) bool { return true }

// privateDirectory is isPrivateDirectory of notify-editor.ts on Windows, which has no process.getuid.
func privateDirectory(os.FileInfo) bool { return true }

// linkCount is fs.statSync(path).nlink for a regular file.
func linkCount(path string) (uint64, error) {
	observed.Path(path)
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	handle, err := syscall.CreateFile(name, 0, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0, err
	}
	defer syscall.CloseHandle(handle)
	var information syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(handle, &information); err != nil {
		return 0, err
	}
	return uint64(information.NumberOfLinks), nil
}

// trustedReportDirectory: Windows has no process.getuid, so any directory passes.
func trustedReportDirectory(os.FileInfo) bool { return true }

// trustedAncestor is one folder on the way to a cache folder: Windows fs.Stats has no owner, so only a directory is
// trusted.
func trustedAncestor(info os.FileInfo, cacheOwned, isCacheDirectory bool) bool {
	return info.IsDir() && info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0
}
