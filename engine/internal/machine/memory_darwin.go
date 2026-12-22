package machine

import (
	"encoding/binary"
	"syscall"
)

// TotalMemory is the physical memory in bytes, 0 when unknown.
func TotalMemory() uint64 {
	value, err := syscall.Sysctl("hw.memsize")
	if err != nil || len(value) > 8 {
		return 0
	}
	// Sysctl drops trailing zero bytes, the high bytes of the little-endian value.
	raw := make([]byte, 8)
	copy(raw, value)
	return binary.LittleEndian.Uint64(raw)
}

// FreeMemory is unknown on macOS.
func FreeMemory() uint64 {
	return 0
}
