//go:build !windows

package checkrun

import (
	"errors"
	"syscall"
)

// processExists is process.kill(pid, 0): only ESRCH says the process is gone.
func processExists(pid int) bool {
	return !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}
