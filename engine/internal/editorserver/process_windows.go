package editorserver

import (
	"strconv"

	"golang.org/x/sys/windows"
)

// lowerPriority keeps background scans behind the editor; restricted hosts may refuse.
func lowerPriority(pid int) {
	handle, err := windows.OpenProcess(windows.PROCESS_SET_INFORMATION, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(handle)
	_ = windows.SetPriorityClass(handle, windows.BELOW_NORMAL_PRIORITY_CLASS)
}

func processAlive(id string) bool {
	pid, err := strconv.ParseUint(id, 10, 32)
	if err != nil {
		return true
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return err == windows.ERROR_ACCESS_DENIED
	}
	defer windows.CloseHandle(handle)
	state, err := windows.WaitForSingleObject(handle, 0)
	return err != nil || state == uint32(windows.WAIT_TIMEOUT)
}
