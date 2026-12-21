//go:build windows

package main

import (
	"os"
	"syscall"
	"unsafe"
)

var getConsoleScreenBufferInfo = syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleScreenBufferInfo")

type consoleCoord struct {
	x, y int16
}

type consoleSmallRect struct {
	left, top, right, bottom int16
}

type consoleScreenBufferInfo struct {
	size              consoleCoord
	cursorPosition    consoleCoord
	attributes        uint16
	window            consoleSmallRect
	maximumWindowSize consoleCoord
}

func terminalColumns(file *os.File) int {
	var info consoleScreenBufferInfo
	ret, _, _ := getConsoleScreenBufferInfo.Call(file.Fd(), uintptr(unsafe.Pointer(&info)))
	if ret == 0 {
		return 0
	}
	cols := int(info.window.right - info.window.left + 1)
	if cols > 0 {
		return cols
	}
	return 0
}
