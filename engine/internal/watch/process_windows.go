package watch

// The processes of one scan are a job object, which Windows also ends when the watch itself is killed.

import (
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const treeShutdownLimit = 10 * time.Second

type processTree struct {
	job windows.Handle
}

func startTree(command *exec.Cmd) (*processTree, error) {
	tree := &processTree{}
	if job, err := windows.CreateJobObject(nil, nil); err == nil {
		var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err == nil {
			tree.job = job
		} else {
			_ = windows.CloseHandle(job)
		}
	}
	// Ctrl+C reaches only the watch, which then ends the scan itself.
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP, HideWindow: true}
	if err := command.Start(); err != nil {
		tree.release()
		return nil, err
	}
	if tree.job != 0 {
		assigned := false
		_ = command.Process.WithHandle(func(handle uintptr) {
			assigned = windows.AssignProcessToJobObject(tree.job, windows.Handle(handle)) == nil
		})
		if !assigned {
			tree.release()
		}
	}
	return tree, nil
}

func (tree *processTree) release() {
	if tree.job != 0 {
		_ = windows.CloseHandle(tree.job)
		tree.job = 0
	}
}

// stop ends the running tree and reports whether all of it is known to have stopped. The job can only be ended at once.
func (tree *processTree) stop(command *exec.Cmd, exited <-chan struct{}, _ bool) bool {
	stopped := tree.job != 0 && windows.TerminateJobObject(tree.job, 1) == nil
	if !stopped {
		_ = command.Process.Kill()
	}
	select {
	case <-exited:
		return stopped
	case <-time.After(treeShutdownLimit):
		return false
	}
}

// verify ends what a scan that exited by itself left running. An abnormal end leaves no tree that could be checked.
func (tree *processTree) verify(expectedExit bool) bool {
	if tree.job != 0 {
		_ = windows.TerminateJobObject(tree.job, 1)
	}
	return expectedExit
}
