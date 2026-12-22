//go:build windows

package system

import (
	"os"

	"golang.org/x/sys/windows"
)

// IsTerminal is `isTTY` of a Node stream over file.
func IsTerminal(file *os.File) bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(file.Fd()), &mode) == nil
}

// TerminalColumns is `columns` of a Node stream over file, 0 when it is no terminal.
func TerminalColumns(file *os.File) int {
	var info windows.ConsoleScreenBufferInfo
	if windows.GetConsoleScreenBufferInfo(windows.Handle(file.Fd()), &info) != nil {
		return 0
	}
	return max(0, int(info.Window.Right-info.Window.Left+1))
}
