//go:build !windows

package system

import (
	"os"

	"golang.org/x/sys/unix"
)

// terminalSize asks the terminal driver, which only a terminal answers: /dev/null is a character device too.
func terminalSize(file *os.File) (*unix.Winsize, error) {
	return unix.IoctlGetWinsize(int(file.Fd()), unix.TIOCGWINSZ)
}

// IsTerminal is `isTTY` of a Node stream over file.
func IsTerminal(file *os.File) bool {
	_, err := terminalSize(file)
	return err == nil
}

// TerminalColumns is `columns` of a Node stream over file, 0 when it is no terminal.
func TerminalColumns(file *os.File) int {
	size, err := terminalSize(file)
	if err != nil {
		return 0
	}
	return int(size.Col)
}
