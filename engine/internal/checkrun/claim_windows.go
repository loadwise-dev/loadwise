package checkrun

import (
	"errors"
	"syscall"
)

// processExists is process.kill(pid, 0) of libuv on Windows: only a process that is gone or has exited is dead.
func processExists(pid int) bool {
	const (
		queryLimitedInformation = 0x1000
		stillActive             = 259
		invalidParameter        = syscall.Errno(87)
	)
	handle, err := syscall.OpenProcess(queryLimitedInformation, false, uint32(pid))
	if err != nil {
		return !errors.Is(err, invalidParameter)
	}
	defer syscall.CloseHandle(handle)
	var code uint32
	return syscall.GetExitCodeProcess(handle, &code) != nil || code == stillActive
}
