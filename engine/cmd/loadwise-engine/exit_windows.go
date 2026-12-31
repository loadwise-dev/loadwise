package main

import (
	"encoding/binary"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// launcherDescriptor is the fourth stream of a process.
const launcherDescriptor = 3

// startupInfo is STARTUPINFOW with the two fields the C runtime passes descriptors in (cbReserved2 and lpReserved2).
type startupInfo struct {
	size                      uint32
	_, desktop, title         *uint16
	x, y, width, height       uint32
	columns, rows             uint32
	fill, flags               uint32
	showWindow, inheritedSize uint16
	inherited                 *byte
	input, output, errors     windows.Handle
}

// launcherStream is the handle of descriptor 3. A parent such as Node lists the handles of the descriptors it gives a
// child as a count, a flag byte for each and then the handles, as the C runtime does; Go opens only the first three.
func launcherStream() *os.File {
	var info startupInfo
	_ = windows.GetStartupInfo((*windows.StartupInfo)(unsafe.Pointer(&info)))
	const countSize, handleSize = 4, 8
	if info.inherited == nil || info.inheritedSize < countSize {
		return nil
	}
	list := unsafe.Slice(info.inherited, int(info.inheritedSize))
	count := int(binary.LittleEndian.Uint32(list))
	position := countSize + count + launcherDescriptor*handleSize
	if count <= launcherDescriptor || position+handleSize > len(list) {
		return nil
	}
	// Every Windows build of the engine is a 64-bit one.
	handle := windows.Handle(binary.LittleEndian.Uint64(list[position:]))
	if kind, err := windows.GetFileType(handle); err != nil || kind != windows.FILE_TYPE_PIPE {
		return nil
	}
	return os.NewFile(uintptr(handle), "launcher")
}

// leaveWorkingDirectory: Windows refuses to remove the folder a process works in.
func leaveWorkingDirectory() { _ = os.Chdir(os.Getenv("SystemRoot")) }
