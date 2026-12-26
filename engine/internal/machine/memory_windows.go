package machine

import (
	"syscall"
	"unsafe"
)

// memoryStatus is MEMORYSTATUSEX.
type memoryStatus struct {
	length               uint32
	memoryLoad           uint32
	totalPhysical        uint64
	availablePhysical    uint64
	totalPageFile        uint64
	availablePageFile    uint64
	totalVirtual         uint64
	availableVirtual     uint64
	availableExtendedVir uint64
}

var globalMemoryStatusEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

// TotalMemory is the physical memory in bytes, 0 when unknown.
func TotalMemory() uint64 {
	return readStatus().totalPhysical
}

// FreeMemory is the available physical memory, os.freemem() of Node; 0 when unknown.
func FreeMemory() uint64 {
	return readStatus().availablePhysical
}

// readStatus is the zero status when the call fails.
func readStatus() memoryStatus {
	status := memoryStatus{}
	status.length = uint32(unsafe.Sizeof(status))
	if ok, _, _ := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&status))); ok == 0 {
		return memoryStatus{}
	}
	return status
}
