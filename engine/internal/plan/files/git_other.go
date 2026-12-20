//go:build !windows

package files

import (
	"os/exec"
	"syscall"
)

func hideWindow(*exec.Cmd) {}

// executableFile is fs.accessSync(path, fs.constants.X_OK).
func executableFile(path string) bool {
	return syscall.Access(path, 1) == nil
}
