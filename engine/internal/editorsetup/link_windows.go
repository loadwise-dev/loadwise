package editorsetup

import (
	"encoding/binary"
	"os"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// linkDirectory makes the junction Node's fs.symlinkSync(..., 'junction') makes: unlike a symbolic link it needs no
// privilege.
func linkDirectory(directory, link string) (failure error) {
	if err := os.Mkdir(link, 0o777); err != nil {
		return err
	}
	defer func() {
		if failure != nil {
			_ = os.Remove(link)
		}
	}()
	name, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return &os.PathError{Op: "symlink", Path: link, Err: err}
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	data := mountPoint(directory)
	var returned uint32
	return windows.DeviceIoControl(handle, windows.FSCTL_SET_REPARSE_POINT, &data[0], uint32(len(data)), nil, 0, &returned, nil)
}

// mountPoint is the REPARSE_DATA_BUFFER of a junction to directory.
func mountPoint(directory string) []byte {
	substitute := utf16.Encode([]rune(`\??\` + directory))
	print := utf16.Encode([]rune(directory))
	const header, names = 8, 8
	substituteBytes, printBytes := 2*len(substitute), 2*len(print)
	dataLength := names + substituteBytes + 2 + printBytes + 2
	data := make([]byte, header+dataLength)
	order := binary.LittleEndian
	order.PutUint32(data, windows.IO_REPARSE_TAG_MOUNT_POINT)
	order.PutUint16(data[4:], uint16(dataLength))
	order.PutUint16(data[10:], uint16(substituteBytes))
	order.PutUint16(data[12:], uint16(substituteBytes+2))
	order.PutUint16(data[14:], uint16(printBytes))
	for index, unit := range substitute {
		order.PutUint16(data[header+names+2*index:], unit)
	}
	for index, unit := range print {
		order.PutUint16(data[header+names+substituteBytes+2+2*index:], unit)
	}
	return data
}
