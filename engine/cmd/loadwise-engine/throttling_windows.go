package main

import (
	"os"
	"syscall"
	"unsafe"
)

const (
	// processPowerThrottling is ProcessPowerThrottling of PROCESS_INFORMATION_CLASS.
	processPowerThrottling = 4
	// powerThrottlingVersion is PROCESS_POWER_THROTTLING_CURRENT_VERSION.
	powerThrottlingVersion = 1
	// throttleExecutionSpeed is PROCESS_POWER_THROTTLING_EXECUTION_SPEED.
	throttleExecutionSpeed = 1
)

// powerThrottlingState is PROCESS_POWER_THROTTLING_STATE.
type powerThrottlingState struct {
	version     uint32
	controlMask uint32
	stateMask   uint32
}

// avoidPowerThrottling keeps Windows from running a check someone waits for at background speed. A console program has
// no window, so Windows may guess that it is background work and hold it to the efficiency cores at a low clock, which
// doubled the time of large checks from one run to the next. Failing only leaves that guess in place, as on Windows
// versions without the setting.
func avoidPowerThrottling() {
	// Background editor scans yield to interactive IDE work and may run on efficiency cores.
	if os.Getenv("LOADWISE_EDITOR_SCAN") == "1" {
		return
	}
	process, err := syscall.GetCurrentProcess()
	if err != nil {
		return
	}
	// Controlling the speed with a clear state bit asks for full speed.
	state := powerThrottlingState{version: powerThrottlingVersion, controlMask: throttleExecutionSpeed}
	setProcessInformation := syscall.NewLazyDLL("kernel32.dll").NewProc("SetProcessInformation")
	if setProcessInformation.Find() != nil {
		return
	}
	_, _, _ = setProcessInformation.Call(uintptr(process), processPowerThrottling,
		uintptr(unsafe.Pointer(&state)), unsafe.Sizeof(state))
}
