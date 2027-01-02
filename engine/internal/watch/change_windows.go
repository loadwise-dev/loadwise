package watch

import (
	"io/fs"
	"unsafe"

	"golang.org/x/sys/windows"
)

// FILE_BASIC_INFO includes the filesystem change time, which FileInfo.Sys omits.
type fileBasicInfo struct {
	creation, accessed, written, changed windows.Filetime
	attributes                           uint32
	_                                    uint32
}

func externalChangeTime(path string, _ fs.FileInfo) int64 {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0
	}
	// Follow links like Stat. Request only metadata and allow concurrent replacement.
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(handle)
	var basic fileBasicInfo
	if windows.GetFileInformationByHandleEx(handle, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))) != nil {
		return 0
	}
	return basic.changed.Nanoseconds()
}
