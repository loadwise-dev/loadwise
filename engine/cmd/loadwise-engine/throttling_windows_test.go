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

func TestAvoidPowerThrottlingSkipsEditorScans(t *testing.T) {
	getProcessInformation := syscall.NewLazyDLL("kernel32.dll").NewProc("GetProcessInformation")
	setProcessInformation := syscall.NewLazyDLL("kernel32.dll").NewProc("SetProcessInformation")
	if getProcessInformation.Find() != nil || setProcessInformation.Find() != nil {
		t.Skip("this Windows version cannot report power throttling")
	}
	process, err := syscall.GetCurrentProcess()
	if err != nil {
		t.Fatal(err)
	}
	// Reset to system-managed (uncontrolled) state before testing the editor scan opt-out.
	reset := powerThrottlingState{version: powerThrottlingVersion, controlMask: 0, stateMask: 0}
	succeeded, _, callErr := setProcessInformation.Call(uintptr(process), processPowerThrottling,
		uintptr(unsafe.Pointer(&reset)), unsafe.Sizeof(reset))
	if succeeded == 0 {
		t.Skipf("SetProcessInformation: %v", callErr)
	}
	t.Setenv("LOADWISE_EDITOR_SCAN", "1")
	avoidPowerThrottling()
	state := powerThrottlingState{version: powerThrottlingVersion}
	succeeded, _, callErr = getProcessInformation.Call(uintptr(process), processPowerThrottling,
		uintptr(unsafe.Pointer(&state)), unsafe.Sizeof(state))
	if succeeded == 0 {
		t.Skipf("GetProcessInformation: %v", callErr)
	}
	if state.controlMask&throttleExecutionSpeed != 0 {
		t.Fatalf("control %#x, want execution speed left uncontrolled for editor scans", state.controlMask)
	}
}
