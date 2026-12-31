//go:build !windows

package watch

// The processes of one scan are a process group. The group can outlive its leader, so it is signalled by its id.

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

const (
	shutdownLimit     = 3 * time.Second
	groupPollInterval = 100 * time.Millisecond
)

type processTree struct{ group int }

func startTree(command *exec.Cmd) (*processTree, error) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := command.Start(); err != nil {
		return nil, err
	}
	return &processTree{group: command.Process.Pid}, nil
}

func (tree *processTree) release() {}

// signal reports whether the group still had a process to signal.
func (tree *processTree) signal(signal syscall.Signal) bool {
	return !errors.Is(syscall.Kill(-tree.group, signal), syscall.ESRCH)
}

func (tree *processTree) stopsInTime() bool {
	deadline := time.Now().Add(shutdownLimit)
	for tree.signal(0) {
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(groupPollInterval)
	}
	return true
}

func (tree *processTree) end(immediate bool) bool {
	if !immediate && (!tree.signal(syscall.SIGTERM) || tree.stopsInTime()) {
		return true
	}
	return !tree.signal(syscall.SIGKILL) || tree.stopsInTime()
}

func (tree *processTree) stop(_ *exec.Cmd, _ <-chan struct{}, immediate bool) bool {
	return tree.end(immediate)
}

func (tree *processTree) verify(bool) bool { return !tree.signal(0) || tree.end(false) }
