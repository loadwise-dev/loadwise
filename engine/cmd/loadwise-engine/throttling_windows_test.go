package main

import (
	"syscall"
	"testing"
	"unsafe"
)

func TestAvoidPowerThrottlingAsksForFullSpeed(t *testing.T) {
	getProcessInformation := syscall.NewLazyDLL("kernel32.dll").NewProc("GetProcessInformation")
	if getProcessInformation.Find() != nil {
		t.Skip("this Windows version cannot report power throttling")
	}
	avoidPowerThrottling()
	process, err := syscall.GetCurrentProcess()
	if err != nil {
		t.Fatal(err)
	}
	state := powerThrottlingState{version: powerThrottlingVersion}
	succeeded, _, callErr := getProcessInformation.Call(uintptr(process), processPowerThrottling,
		uintptr(unsafe.Pointer(&state)), unsafe.Sizeof(state))
	if succeeded == 0 {
		t.Skipf("GetProcessInformation: %v", callErr)
	}
	if state.controlMask&throttleExecutionSpeed == 0 || state.stateMask&throttleExecutionSpeed != 0 {
		t.Fatalf("control %#x state %#x, want execution speed controlled and not throttled", state.controlMask, state.stateMask)
	}
}
