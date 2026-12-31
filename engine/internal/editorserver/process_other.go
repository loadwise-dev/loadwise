//go:build !windows

package editorserver

import (
	"errors"
	"strconv"
	"syscall"
)

const belowNormal = 10

// lowerPriority keeps background scans behind the editor; restricted hosts may refuse.
func lowerPriority(pid int) { _ = syscall.Setpriority(syscall.PRIO_PROCESS, pid, belowNormal) }

func processAlive(id string) bool {
	pid, err := strconv.Atoi(id)
	if err != nil {
		return true
	}
	return !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}
